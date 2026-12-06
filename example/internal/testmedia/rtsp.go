package testmedia

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

// RTSPOptions configure RTSPServer.
type RTSPOptions struct {
	NoAudio  bool // offer video only
	Realtime bool // pace packets by their time instead of sending at once
	Loop     bool // repeat the clip until the client goes away
}

// RTSPServer starts a fake RTSP camera on 127.0.0.1 that streams the clip
// (H.264, plus AAC unless NoAudio) as RTP over the RTSP connection. Each
// connection gets its own session. It returns the rtsp:// URL.
func RTSPServer(t testing.TB, opts RTSPOptions) string {
	t.Helper()
	vcd, video := Video(t)
	acd, audio := Audio(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &rtspServer{opts: opts, vcd: vcd.(h264parser.CodecData), acd: acd.(aacparser.CodecData), video: video, audio: audio}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return "rtsp://" + ln.Addr().String() + "/cam"
}

type rtspServer struct {
	opts         RTSPOptions
	vcd          h264parser.CodecData
	acd          aacparser.CodecData
	video, audio []av.Packet
}

func (s *rtspServer) sdp() string {
	b := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=testmedia\r\nt=0 0\r\n" +
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n" +
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" +
		base64.StdEncoding.EncodeToString(s.vcd.SPS()) + "," + base64.StdEncoding.EncodeToString(s.vcd.PPS()) +
		"\r\na=control:track0\r\n"
	if !s.opts.NoAudio {
		b += fmt.Sprintf("m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/%d/%d\r\n", s.acd.SampleRate(), s.acd.ChannelLayout().Count()) +
			"a=fmtp:97 streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=" +
			hex.EncodeToString(s.acd.MPEG4AudioConfigBytes()) + "\r\na=control:track1\r\n"
	}
	return b
}

func (s *rtspServer) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	var mu sync.Mutex // guards writes to c
	done := make(chan struct{})
	defer close(done)
	playing := false
	for {
		// The client may send interleaved RTCP: skip it.
		if b, err := br.Peek(1); err != nil {
			return
		} else if b[0] == '$' {
			var hdr [4]byte
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				return
			}
			if _, err := br.Discard(int(binary.BigEndian.Uint16(hdr[2:]))); err != nil {
				return
			}
			continue
		}
		tp := textproto.NewReader(br)
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		if line == "" {
			continue
		}
		hdr, err := tp.ReadMIMEHeader()
		if err != nil {
			return
		}
		if n, _ := strconv.Atoi(hdr.Get("Content-Length")); n > 0 {
			br.Discard(n)
		}
		method := strings.Fields(line)[0]
		extra, body := "", ""
		switch method {
		case "OPTIONS":
			extra = "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN, GET_PARAMETER\r\n"
		case "DESCRIBE":
			extra, body = "Content-Type: application/sdp\r\n", s.sdp()
		case "SETUP":
			extra = "Session: 12345678;timeout=60\r\nTransport: " + hdr.Get("Transport") + "\r\n"
		case "PLAY":
			extra = "Session: 12345678\r\n"
		case "TEARDOWN":
			mu.Lock()
			fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", hdr.Get("Cseq"))
			mu.Unlock()
			return
		}
		mu.Lock()
		_, err = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", hdr.Get("Cseq"), extra, len(body), body)
		mu.Unlock()
		if err != nil {
			return
		}
		if method == "PLAY" && !playing {
			playing = true
			go s.stream(c, &mu, done)
		}
	}
}

// stream sends the clip as RTP: video on channel 0, audio on channel 2.
func (s *rtspServer) stream(c net.Conn, mu *sync.Mutex, done chan struct{}) {
	var pkts []av.Packet
	if s.opts.NoAudio {
		pkts = s.video
	} else {
		pkts = Interleave(s.video, s.audio)
	}
	// A loop lasts until the end of its longest track, in whole frames,
	// so time never goes back on any track.
	var end time.Duration
	for _, p := range pkts {
		end = max(end, p.Time+p.Duration)
	}
	clipLen := (end + FrameDuration - 1) / FrameDuration * FrameDuration
	var seq [2]uint16
	start := time.Now()
	send := func(ch byte, payload []byte, pt byte, ts uint32, marker bool) error {
		track := ch / 2
		b := make([]byte, 4+12+len(payload))
		b[0], b[1] = '$', ch
		binary.BigEndian.PutUint16(b[2:], uint16(12+len(payload)))
		b[4] = 0x80
		b[5] = pt
		if marker {
			b[5] |= 0x80
		}
		binary.BigEndian.PutUint16(b[6:], seq[track])
		seq[track]++
		binary.BigEndian.PutUint32(b[8:], ts)
		binary.BigEndian.PutUint32(b[12:], 0x1234+uint32(track))
		copy(b[16:], payload)
		mu.Lock()
		defer mu.Unlock()
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := c.Write(b)
		return err
	}
	for loop := 0; ; loop++ {
		offset := time.Duration(loop) * clipLen
		for _, p := range pkts {
			at := offset + p.Time
			if s.opts.Realtime {
				select {
				case <-time.After(time.Until(start.Add(at))):
				case <-done:
					return
				}
			}
			var err error
			if p.Idx == 0 {
				err = s.sendVideo(send, p.Data, uint32(at*90000/time.Second))
			} else {
				au := make([]byte, 4+len(p.Data))
				au[1] = 16 // AU-headers-length in bits
				binary.BigEndian.PutUint16(au[2:], uint16(len(p.Data)<<3))
				copy(au[4:], p.Data)
				err = send(2, au, 97, uint32(at*time.Duration(s.acd.SampleRate())/time.Second), true)
			}
			if err != nil {
				return
			}
		}
		if !s.opts.Loop {
			// Keep the session open so the client sees no error.
			<-done
			return
		}
	}
}

// sendVideo packetizes one AVCC access unit: single NAL unit packets, FU-A
// for large NAL units.
func (s *rtspServer) sendVideo(send func(byte, []byte, byte, uint32, bool) error, au []byte, ts uint32) error {
	nalus, _ := h264parser.SplitNALUs(au)
	const mtu = 1200
	for i, n := range nalus {
		last := i == len(nalus)-1
		if len(n) <= mtu {
			if err := send(0, n, 96, ts, last); err != nil {
				return err
			}
			continue
		}
		hdr, data := n[0], n[1:]
		for first := true; len(data) > 0; first = false {
			k := min(mtu, len(data))
			fu := []byte{hdr&0xe0 | 28, hdr & 0x1f}
			if first {
				fu[1] |= 0x80
			}
			if k == len(data) {
				fu[1] |= 0x40
			}
			if err := send(0, append(fu, data[:k]...), 96, ts, last && k == len(data)); err != nil {
				return err
			}
			data = data[k:]
		}
	}
	return nil
}
