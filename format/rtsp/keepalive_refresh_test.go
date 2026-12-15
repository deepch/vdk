package rtsp

import (
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func playWithSession(t *testing.T, c *Client, b net.Conn, r *textproto.Reader, seq int, reply string) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.Play() }()
	expectMethod(t, r, "PLAY", seq)
	if _, err := fmt.Fprint(b, reply); err != nil {
		t.Fatal(err)
	}
	return <-done
}

func playReply(seq int, status int, session string) string {
	return fmt.Sprintf("RTSP/1.0 %d Reply\r\nCSeq: %d\r\nSession: %s\r\n\r\n", status, seq, session)
}

func TestPlayRefreshInterval(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, tc := range []struct {
			name     string
			reply    string
			override time.Duration
			want     time.Duration
			rejected bool
		}{
			{"shorter", playReply(2, 200, "camera;timeout=2"), 0, time.Second, false},
			{"manual", playReply(2, 200, "camera;timeout=2"), 4 * time.Second, 4 * time.Second, false},
			{"missing", playReply(2, 200, "camera"), 0, 30 * time.Second, false},
			{"invalid", playReply(2, 200, "camera;timeout=bad"), 0, 30 * time.Second, false},
			{"foreign", playReply(2, 200, "other;timeout=2"), 0, 30 * time.Second, false},
			{"duplicate", playReply(2, 200, "camera;timeout=2\r\nCSeq: 99") + playReply(2, 200, "camera"), 0, 30 * time.Second, false},
			{"unmatched", playReply(99, 200, "camera;timeout=2") + playReply(2, 200, "camera"), 0, 30 * time.Second, false},
			{"provisional", playReply(2, 100, "camera;timeout=2") + playReply(2, 200, "camera"), 0, 30 * time.Second, false},
			{"rejected", playReply(2, 455, "camera;timeout=2"), 0, 30 * time.Second, true},
		} {
			t.Run(fmt.Sprintf("udp=%t/%s", udp, tc.name), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, b, r := keepalivePipe(t, udp, tc.override)
					b.SetDeadline(time.Now().Add(70 * time.Second))
					if err := playWithSession(t, c, b, r, 1, playReply(1, 200, "camera;timeout=60")); err != nil {
						t.Fatal(err)
					}
					reader, done := c.conn.playback.Load(), c.conn.keepalive.done
					time.Sleep(500 * time.Millisecond)
					if err := playWithSession(t, c, b, r, 2, tc.reply); (err != nil) != tc.rejected {
						t.Fatalf("second PLAY: %v", err)
					}
					if reader != c.conn.playback.Load() || done != c.conn.keepalive.done {
						t.Fatal("PLAY replaced the reader or timer worker")
					}
					period := tc.want
					if udp {
						period = min(period, udpKeepAlive)
					}
					first := period - 500*time.Millisecond
					if tc.name == "shorter" {
						first = period
					}
					for i, wait := range []time.Duration{first, period} {
						start := time.Now()
						expectMethod(t, r, "OPTIONS", 3+i)
						if elapsed := time.Since(start); elapsed != wait {
							t.Fatalf("OPTIONS after %v, want %v", elapsed, wait)
						}
					}
					closed := make(chan error, 1)
					go func() { closed <- c.Close() }()
					expectMethod(t, r, "TEARDOWN", 5)
					if err := <-closed; err != nil {
						t.Fatal(err)
					}
					select {
					case <-done:
					default:
						t.Fatal("timer still running")
					}
					select {
					case <-reader.done:
					default:
						t.Fatal("reader still running")
					}
				})
			})
		}
	}
}

// A reply may arrive while the current OPTIONS write is stalled. Neither
// applying the new interval nor shutting down should wait for that write.
func TestPlayRefreshDuringBlockedOptions(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(fmt.Sprintf("udp=%t", udp), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, r := keepalivePipe(t, udp, 0)
				c.RtspTimeout = time.Minute // Let the second PLAY span a full keepalive interval.
				b.SetDeadline(time.Now().Add(time.Minute))
				if err := playWithSession(t, c, b, r, 1, playReply(1, 200, "camera;timeout=60")); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- c.Play() }()
				expectMethod(t, r, "PLAY", 2)
				time.Sleep(c.keepAliveInterval() + time.Millisecond)
				synctest.Wait()
				start := time.Now()
				if _, err := fmt.Fprint(b, playReply(2, 200, "camera;timeout=2")); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if c.keepAliveInterval() != time.Second {
					t.Fatal("PLAY did not refresh the timeout")
				}
				go func() { done <- c.Close() }()
				synctest.Wait()
				expectMethod(t, r, "TEARDOWN", 4)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("blocked OPTIONS delayed PLAY or Close by %v", elapsed)
				}
			})
		})
	}
}

func TestPlayStartsKeepaliveOnlyForMatchedCSeq(t *testing.T) {
	for _, tc := range []struct {
		name, headers string
		valid         bool
	}{
		{"duplicate", "CSeq: 2\r\nCSeq: 99\r\n", false},
		{"missing", "", false},
		{"malformed", "CSeq: two\r\n", false},
		{"unmatched", "CSeq: 99\r\n", false},
		{"matched", "CSeq: 2\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, r := keepalivePipe(t, false, 0)
				c.RtspTimeout = 500 * time.Millisecond
				b.SetDeadline(time.Now().Add(5 * time.Second))
				if err := playWithSession(t, c, b, r, 1, playReply(1, 200, "camera")); err != nil {
					t.Fatal(err)
				}
				if c.conn.playback.Load() != nil || c.conn.keepalive.done != nil {
					t.Fatal("expected synchronous TCP after first PLAY")
				}
				reply := "RTSP/1.0 200 OK\r\n" + tc.headers + "Session: camera;timeout=2\r\n\r\n"
				err := playWithSession(t, c, b, r, 2, reply)
				if !tc.valid {
					if err == nil {
						t.Error("accepted invalid or unmatched CSeq")
					}
					if c.sessionID() != "camera" || c.conn.sessionTimeout != 0 || c.conn.playback.Load() != nil || c.conn.keepalive.done != nil {
						t.Errorf("unexpected playback transition: session %q, timeout %v", c.sessionID(), c.conn.sessionTimeout)
					}
					b.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
					if line, err := r.ReadLine(); !errors.Is(err, os.ErrDeadlineExceeded) {
						t.Fatalf("expected silence, got %q (%v)", line, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if c.sessionID() != "camera" || c.conn.sessionTimeout != 2*time.Second {
					t.Fatalf("session %q timeout %v", c.sessionID(), c.conn.sessionTimeout)
				}
				for seq := 3; seq <= 4; seq++ {
					start := time.Now()
					expectMethod(t, r, "OPTIONS", seq)
					if elapsed := time.Since(start); elapsed != time.Second {
						t.Fatalf("OPTIONS after %v", elapsed)
					}
				}
			})
		})
	}
}
