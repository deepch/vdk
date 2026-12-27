package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// Use a virtual clock so the production default can be tested without sleeps
// on the wall clock. The peer closes late to catch unbounded operations.
func TestCommandBudget(t *testing.T) {
	for _, name := range []string{"queued", "write", "silent", "header", "body", "interim", "retry", "play", "setup", "read"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := net.Pipe()
				defer a.Close()
				defer b.Close()
				c := &Client{conn: &connWithTimeout{Conn: a}, requestUri: "rtsp://cam/live"}
				c.brconn = bufio.NewReader(c.conn)
				limit := 10 * time.Second
				if name == "retry" || name == "play" {
					limit = time.Second
					c.RtspTimeout = limit
				}
				stop := time.AfterFunc(3*limit, func() { b.Close() })
				defer stop.Stop()
				go func() {
					if name == "write" || name == "read" {
						return
					}
					r := textproto.NewReader(bufio.NewReader(b))
					if name == "play" {
						time.Sleep(limit / 2)
					}
					r.ReadLine()
					r.ReadMIMEHeader()
					switch name {
					case "header":
						fmt.Fprint(b, "RTSP/1.0 200 OK\r\nCS")
					case "body":
						fmt.Fprint(b, "RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Length: 5\r\n\r\na")
					case "interim":
						for i := 0; i < 3; i++ {
							if _, err := fmt.Fprint(b, handshakeReply(100, "1", "", "")); err != nil {
								return
							}
							time.Sleep(limit / 3)
						}
					case "retry":
						time.Sleep(limit / 2)
						fmt.Fprint(b, handshakeReply(503, "1", "", ""))
						r.ReadLine()
						r.ReadMIMEHeader()
					}
				}()
				start := time.Now()
				var err error
				switch name {
				case "queued":
					c.conn.wmu.Lock()
					err = c.Options()
					c.conn.wmu.Unlock()
				case "retry":
					_, err = c.Describe()
				case "play":
					err = c.Play()
				case "setup":
					c.stage = stageDescribeDone
					c.streams = testClient().streams
					c.setupBase, _ = setupBaseURL(c.requestUri, nil)
					err = c.Setup([]int{0})
				case "read":
					_, err = c.ReadResponse()
				default:
					err = c.Options()
				}
				if elapsed := time.Since(start); !errors.Is(err, os.ErrDeadlineExceeded) || elapsed != limit || !c.conn.readLimit.IsZero() {
					t.Fatalf("elapsed %v, want %v, error %v", elapsed, limit, err)
				}
			})
		})
	}
}

func TestCommandTimeoutLeavesMediaOpen(t *testing.T) {
	for _, mode := range []string{"tcp", "tcp-playback", "udp"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				interval := time.Minute
				if mode == "tcp" {
					interval = 0
				}
				c, b, r := keepalivePipe(t, mode == "udp", interval)
				b.SetDeadline(time.Now().Add(time.Minute))
				if err := playWithSession(t, c, b, r, 1, playReply(1, 200, "camera")); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Streams(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				if mode != "tcp" {
					start := time.Now()
					go func() { done <- c.Play() }()
					expectMethod(t, r, "PLAY", 2)
					fmt.Fprint(b, playReply(2, 100, "camera"))
					if err := <-done; !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != 10*time.Second {
						t.Fatalf("repeat PLAY: %v after %v", err, time.Since(start))
					}
				}
				go func() { _, err := c.ReadPacket(); done <- err }()
				time.Sleep(11 * time.Second)
				synctest.Wait()
				select {
				case err := <-done:
					t.Fatalf("media read returned early: %v", err)
				default:
				}
				frame := block(1, 8, true, 1, 0, []byte{1, 2, 3, 4})
				if c.udp != nil {
					c.udp.packets <- udpPacket{stream: 1, data: frame[4:]}
				} else if _, err := b.Write(frame); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestSilentTLSHandshake(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// The listener's backlog accepts TCP but never answers the ClientHello.
	stop := time.AfterFunc(2*time.Second, func() { listener.Close() })
	defer stop.Stop()
	c, err := DialTimeout("rtsps://"+listener.Addr().String(), 100*time.Millisecond)
	if c != nil {
		c.Close()
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) || !retryTransport(err) {
		t.Fatalf("expected retryable TLS timeout, got %v", err)
	}
}

func TestSilentProbeDefaults(t *testing.T) {
	for _, mode := range []string{"tcp", "tcp-playback", "udp"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				interval := time.Minute
				if mode == "tcp" {
					interval = 0
				}
				c, b, r := keepalivePipe(t, mode == "udp", interval)
				c.setupIdx = []int{0, 1}
				b.SetDeadline(time.Now().Add(time.Minute))
				if err := playWithSession(t, c, b, r, 1, playReply(1, 200, "camera")); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				_, err := c.Streams()
				if err == nil || !retryTransport(err) || time.Since(start) != 10*time.Second || len(c.probed) != 0 || c.stage != stageWaitCodecData {
					t.Fatalf("probe returned %v after %v, stage %d", err, time.Since(start), c.stage)
				}
			})
		})
	}
}
