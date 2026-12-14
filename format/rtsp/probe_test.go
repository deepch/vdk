package rtsp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func probeClient(t *testing.T, data []byte) *Client {
	c := testClient()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	go io.Copy(io.Discard, b)
	c.conn = &connWithTimeout{Conn: a}
	c.brconn = bufio.NewReader(bytes.NewReader(data))
	c.wmu = new(sync.Mutex)
	c.setupIdx = []int{0, 1}
	c.stage = stageWaitCodecData
	return c
}

func TestProbeReplay(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(fmt.Sprintf("udp=%v", udp), func(t *testing.T) {
			audio := []byte{1, 2, 3, 4}
			blocks := [][]byte{
				block(1, 8, true, 1, 0, audio),
				block(0, 96, false, 1, 0, udpTestSPS),
				block(0, 96, false, 2, 0, udpTestPPS),
				block(0, 96, true, 3, 0, idrSlice1),
				block(0, 96, true, 4, 3600, pSlice),
			}
			c := probeClient(t, bytes.Join(blocks, nil))
			if udp {
				c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
				c.RtspTimeout = 100 * time.Millisecond
				for _, b := range blocks {
					c.udp.packets <- udpPacket{stream: int(b[1] / 2), data: b[4:]}
				}
			}
			if _, err := c.Streams(); err != nil {
				t.Fatal(err)
			}
			for i, data := range [][]byte{audio, avcc(idrSlice1), avcc(pSlice)} {
				p, err := c.ReadPacket()
				if err != nil || !bytes.Equal(p.Data, data) || p.Idx != []int8{1, 0, 0}[i] || p.IsKeyFrame != (i == 1) || p.Time != []time.Duration{0, 0, 40 * time.Millisecond}[i] {
					t.Fatalf("packet %d = %+v, %v", i, p, err)
				}
			}
		})
	}
}

func TestProbeBound(t *testing.T) {
	for _, b := range [][]byte{block(1, 8, true, 1, 0, []byte{1, 2, 3, 4}),
		block(0, 96, false, 1, 0, udpTestSPS)} {
		c := probeClient(t, bytes.Repeat(b, 5000))
		if _, err := c.Streams(); err == nil || !strings.Contains(err.Error(), "probe") {
			t.Errorf("expected probe limit, got %v", err)
		}
	}
}

func TestProbeByteLimit(t *testing.T) {
	// Large audio packets exhaust the byte budget well before the count limit.
	b := block(1, 8, true, 1, 0, make([]byte, 32<<10))
	c := probeClient(t, bytes.Repeat(b, 513))
	if _, err := c.Streams(); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("expected byte limit, got %v", err)
	}
}

func TestProbeDeadline(t *testing.T) {
	c := probeClient(t, nil)
	c.brconn = bufio.NewReader(c.conn)
	c.RtspTimeout = 25 * time.Millisecond
	if _, err := c.Streams(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected read timeout, got %v", err)
	}
}

func TestProbeAACConfig(t *testing.T) {
	for _, config := range []string{"", "a=fmtp:96 config=12\r\n"} {
		body := "v=0\r\nm=audio 0 RTP/AVP 96\r\na=rtpmap:96 MPEG4-GENERIC/48000/2\r\n" + config
		c := probeClient(t, []byte(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)))
		if _, err := c.Describe(); err != nil {
			t.Fatal(err)
		}
		c.DisableAudio = true
		if len(c.setupIndexes()) != 0 {
			t.Fatal("disabled AAC selected")
		}
		c.DisableAudio = false
		if err := c.SetupAll(); err == nil || !strings.Contains(err.Error(), "aac sdp config") {
			t.Errorf("expected AAC config error, got %v", err)
		}
	}
}

func TestProbeKeepalive(t *testing.T) {
	c := probeClient(t, bytes.Join([][]byte{
		block(1, 8, true, 1, 0, []byte{1, 2, 3, 4}),
		block(1, 8, true, 2, 160, []byte{5, 6, 7, 8}),
		block(0, 96, false, 1, 0, udpTestSPS),
		block(0, 96, false, 2, 0, udpTestPPS),
	}, nil))
	c.RtpKeepAliveTimeout = time.Millisecond
	c.rtpKeepaliveTimer = time.Now().Add(-time.Second)
	if _, err := c.Streams(); err != nil {
		t.Fatal(err)
	}
	if c.cseq == 0 {
		t.Error("no OPTIONS during probe")
	}
	for _, first := range []byte{1, 5} {
		before := c.cseq
		time.Sleep(5 * c.RtpKeepAliveTimeout)
		pkt, err := c.ReadPacket()
		if err != nil || len(pkt.Data) == 0 || pkt.Data[0] != first {
			t.Fatalf("replayed packet %v, %v", pkt, err)
		}
		if c.cseq != before+1 {
			t.Errorf("expected one OPTIONS while replaying packet %d", first)
		}
	}
}
