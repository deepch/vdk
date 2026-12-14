package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func keepalivePipe(t *testing.T, udp bool, interval time.Duration) (*Client, net.Conn, *textproto.Reader) {
	t.Helper()
	a, b := net.Pipe()
	c := testClient()
	c.conn = &connWithTimeout{Conn: a}
	c.brconn = bufio.NewReader(c.conn)
	c.session = "camera"
	c.requestUri = "rtsp://camera/live"
	c.setupIdx = []int{1}
	c.channels = []channelPair{{0, 1}, {2, 3}}
	c.stage = stageSetupDone
	c.RtpKeepAliveTimeout = interval
	if udp {
		c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
	}
	t.Cleanup(func() { b.Close(); c.Close() })
	b.SetDeadline(time.Now().Add(2 * time.Second))
	return c, b, textproto.NewReader(bufio.NewReader(b))
}

func expectMethod(t *testing.T, r *textproto.Reader, method string, seq int) {
	t.Helper()
	line, err := r.ReadLine()
	if err != nil || !strings.HasPrefix(line, method+" ") {
		t.Fatalf("want %s, got %q (%v)", method, line, err)
	}
	h, err := r.ReadMIMEHeader()
	if err != nil || h.Get("CSeq") != fmt.Sprint(seq) || h.Get("Session") != "camera" {
		t.Fatalf("headers %v (%v)", h, err)
	}
}

func playPipe(t *testing.T, c *Client, b net.Conn, r *textproto.Reader) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Play() }()
	expectMethod(t, r, "PLAY", 1)
	if _, err := fmt.Fprint(b, "RTSP/1.0 200 OK\r\nCSeq: 1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestIdleKeepalive(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(fmt.Sprint("udp=", udp), func(t *testing.T) {
			c, b, r := keepalivePipe(t, udp, 20*time.Millisecond)
			playPipe(t, c, b, r)
			expectMethod(t, r, "OPTIONS", 2)
			done := make(chan error, 1)
			go func() { _, err := c.ReadPacket(); done <- err }()
			if _, err := fmt.Fprint(b, "RTSP/1.0 200 OK\r\nCSeq: 2\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			expectMethod(t, r, "OPTIONS", 3)
			c.Close()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected read failure")
				}
			case <-time.After(time.Second):
				t.Fatal("read blocked after Close")
			}
		})
	}
}

func TestProbeKeepalive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
		c.setupIdx = []int{0, 1}
		playPipe(t, c, b, r)
		done := make(chan error, 1)
		go func() { _, err := c.Streams(); done <- err }()
		expectMethod(t, r, "OPTIONS", 2)
		if _, err := fmt.Fprint(b, "RTSP/1.0 200 OK\r\nCSeq: 2\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		for _, p := range [][]byte{
			block(1, 8, true, 1, 0, []byte{1, 2, 3, 4}),
			block(1, 8, true, 2, 160, []byte{5, 6, 7, 8}),
			block(0, 96, false, 1, 0, udpTestSPS),
			block(0, 96, false, 2, 0, udpTestPPS),
		} {
			if _, err := b.Write(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		for i, first := range []byte{1, 5} {
			expectMethod(t, r, "OPTIONS", 3+i)
			pkt, err := c.ReadPacket()
			if err != nil || len(pkt.Data) == 0 || pkt.Data[0] != first {
				t.Fatalf("replayed packet %v, %v", pkt, err)
			}
		}
	})
}

func TestKeepaliveCopyAndRTCP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
		playPipe(t, c, b, r)
		clone, err := c.HandleCodecDataChange()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SendRtpKeepalive(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(110 * time.Millisecond)
		// The timer is now blocked writing the first OPTIONS.
		synctest.Wait()
		done := make(chan error, 1)
		go func() { done <- clone.WriteRTCP(0, []byte{0x80, 201, 0, 0}) }()
		if err := clone.SendRtpKeepalive(); err != nil {
			t.Fatal(err)
		}
		expectMethod(t, r, "OPTIONS", 2)
		var frame [8]byte
		if _, err := io.ReadFull(r.R, frame[:]); err != nil || frame != [8]byte{'$', 3, 0, 4, 0x80, 201, 0, 0} {
			t.Fatalf("RTCP %x, %v", frame, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		go func() { done <- clone.Teardown() }()
		expectMethod(t, r, "TEARDOWN", 3)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		b.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		if _, err := r.ReadLine(); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected request after TEARDOWN: %v", err)
		}
	})
}

func TestKeepaliveBlockedWrite(t *testing.T) {
	for _, closeEarly := range []bool{false, true} {
		t.Run(fmt.Sprint("close=", closeEarly), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
				c.RtspTimeout = 300 * time.Millisecond
				playPipe(t, c, b, r)
				time.Sleep(110 * time.Millisecond)
				synctest.Wait()
				if closeEarly {
					done := make(chan error, 1)
					go func() { done <- c.WriteRTCP(0, []byte{0x80, 201, 0, 0}) }()
					start := time.Now()
					c.Close()
					if time.Since(start) > 0 || <-done == nil {
						t.Fatal("Close did not interrupt writers")
					}
				} else {
					time.Sleep(310 * time.Millisecond)
					synctest.Wait()
					if _, err := r.ReadLine(); !errors.Is(err, io.EOF) {
						t.Fatalf("expected closed connection after write timeout: %v", err)
					}
				}
			})
		})
	}
}

func TestKeepaliveWaitsForPlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
		done := make(chan error, 1)
		go func() { done <- c.Play() }()
		expectMethod(t, r, "PLAY", 1)
		fmt.Fprint(b, "RTSP/1.0 100 Continue\r\nCSeq: 1\r\n\r\n")
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(b, "RTSP/1.0 455 Error\r\nCSeq: 1\r\n\r\n")
		if err := <-done; err == nil {
			t.Fatal("PLAY accepted")
		}
		b.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		if _, err := r.ReadLine(); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected request after failed PLAY: %v", err)
		}
	})
}

func TestKeepaliveSlowConsumer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
		playPipe(t, c, b, r)
		sent := make(chan error, 1)
		go func() {
			for i := range 256 {
				if _, err := b.Write(block(1, 8, true, uint16(i+1), uint32(i*160), []byte{byte(i)})); err != nil {
					sent <- err
					return
				}
			}
			sent <- nil
		}()
		// The first interleaved block is still pending while OPTIONS is written.
		expectMethod(t, r, "OPTIONS", 2)
		expectMethod(t, r, "OPTIONS", 3)
		for i := range 256 {
			pkt, err := c.ReadPacket()
			if err != nil || len(pkt.Data) != 1 || pkt.Data[0] != byte(i) {
				t.Fatalf("packet %d: %x, %v", i, pkt.Data, err)
			}
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	})
}

func TestKeepaliveDefaults(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(fmt.Sprint("udp=", udp), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, r := keepalivePipe(t, udp, 0)
				playPipe(t, c, b, r)
				b.SetDeadline(time.Now().Add(26 * time.Second))
				if udp {
					start := time.Now()
					expectMethod(t, r, "OPTIONS", 2)
					if time.Since(start) != 25*time.Second {
						t.Fatal("UDP keepalive interval changed")
					}
				} else if _, err := r.ReadLine(); !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("unexpected TCP keepalive: %v", err)
				}
			})
		})
	}
}
