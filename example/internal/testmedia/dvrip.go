package testmedia

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/codec/h264parser"
)

// DVRIPDevice starts a fake DVR-IP (Xiongmai) camera on 127.0.0.1 that
// accepts any login and streams the H.264 clip with G.711 A-law audio,
// then keeps the session open. It returns the dvrip:// URL.
func DVRIPDevice(t testing.TB) string {
	t.Helper()
	vcd, video := Video(t)
	h := vcd.(h264parser.CodecData)
	var media []byte
	for i, p := range video {
		nalus, _ := h264parser.SplitNALUs(p.Data)
		var annexB []byte
		if p.IsKeyFrame {
			nalus = append([][]byte{h.SPS(), h.PPS()}, nalus...)
		}
		for _, n := range nalus {
			annexB = append(append(annexB, 0, 0, 0, 1), n...)
		}
		if p.IsKeyFrame {
			b := []byte{0, 0, 1, 0xfc, 2, 25, byte(h.Width() / 8), byte(h.Height() / 8)}
			b = binary.LittleEndian.AppendUint32(b, 0)
			b = binary.LittleEndian.AppendUint32(b, uint32(len(annexB)))
			media = append(media, append(b, annexB...)...)
		} else {
			b := binary.LittleEndian.AppendUint32([]byte{0, 0, 1, 0xfd}, uint32(len(annexB)))
			media = append(media, append(b, annexB...)...)
		}
		if i%2 == 1 { // 80 ms of 8 kHz A-law silence every other frame
			b := binary.LittleEndian.AppendUint16([]byte{0, 0, 1, 0xfa, 0x0e, 2}, 640)
			silence := make([]byte, 640)
			for j := range silence {
				silence[j] = 0xd5
			}
			media = append(media, append(b, silence...)...)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveDVRIP(c, media)
		}
	}()
	return "dvrip://admin:@" + ln.Addr().String() + "/Main"
}

const (
	dvripLogin        = 1000
	dvripKeepAlive    = 1006
	dvripMonitorStart = 1410
	dvripMonitorData  = 1412
	dvripMonitorClaim = 1413
)

func dvripMessage(msgID uint16, body []byte) []byte {
	b := make([]byte, 20, 20+len(body))
	b[0] = 0xff
	binary.LittleEndian.PutUint32(b[4:], 0x1b)
	binary.LittleEndian.PutUint16(b[14:], msgID)
	binary.LittleEndian.PutUint32(b[16:], uint32(len(body)))
	return append(b, body...)
}

func dvripReply(c net.Conn, msgID uint16, v map[string]any) error {
	body, _ := json.Marshal(v)
	_, err := c.Write(dvripMessage(msgID, append(body, '\n', 0)))
	return err
}

func readDVRIP(c net.Conn) (uint16, error) {
	var hdr [20]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return 0, err
	}
	_, err := io.CopyN(io.Discard, c, int64(binary.LittleEndian.Uint32(hdr[16:])))
	return binary.LittleEndian.Uint16(hdr[14:]), err
}

func serveDVRIP(c net.Conn, media []byte) {
	defer c.Close()
	// login, claim, start
	for _, want := range []uint16{dvripLogin, dvripMonitorClaim, dvripMonitorStart} {
		id, err := readDVRIP(c)
		if err != nil || id != want {
			return
		}
		if err := dvripReply(c, id+1, map[string]any{"Ret": 100, "SessionID": "0x0000001B", "AliveInterval": 20}); err != nil {
			return
		}
	}
	var mu sync.Mutex // one message at a time
	gone := make(chan struct{})
	go func() { // answer keepalives, notice when the client leaves
		defer close(gone)
		for {
			id, err := readDVRIP(c)
			if err != nil {
				return
			}
			if id == dvripKeepAlive {
				mu.Lock()
				dvripReply(c, dvripKeepAlive+1, map[string]any{"Ret": 100})
				mu.Unlock()
			}
		}
	}()
	for off := 0; off < len(media); {
		n := min(8192, len(media)-off)
		mu.Lock()
		_, err := c.Write(dvripMessage(dvripMonitorData, media[off:off+n]))
		mu.Unlock()
		if err != nil {
			return
		}
		off += n
	}
	// Keep the session open until the client leaves.
	select {
	case <-gone:
	case <-time.After(time.Minute):
	}
}
