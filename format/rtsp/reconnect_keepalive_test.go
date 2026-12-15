package rtsp

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type countedReconnectConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *countedReconnectConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestReconnectKeepaliveWrite(t *testing.T) {
	for _, tc := range []struct {
		name         string
		udp          bool
		firstSession string
	}{
		{"tcp-sync", false, "camera"},
		{"tcp-playback", false, "camera;timeout=60"},
		{"udp", true, "camera;timeout=60"},
	} {
		for _, mode := range []string{"zero", "partial", "deadline"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, b, r := keepalivePipe(t, tc.udp, 0)
					socket := &countedReconnectConn{Conn: c.conn.Conn}
					c.conn.Conn = socket
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					c.conn.ctx = ctx
					c.conn.watchCancellation()
					c.reconnect = true
					c.RtspTimeout = 300 * time.Millisecond
					for i, session := range []string{tc.firstSession, "camera;timeout=2"} {
						if err := playWithSession(t, c, b, r, i+1, playReply(i+1, 200, session)); err != nil {
							t.Fatal(err)
						}
						if i == 0 && (c.conn.playback.Load() == nil) != (tc.firstSession == "camera") {
							t.Fatal("unexpected initial PLAY reader")
						}
					}
					pb, ka := c.conn.playback.Load(), c.conn.keepalive.done
					time.Sleep(time.Second)
					synctest.Wait()
					if !c.conn.keepalive.writing {
						t.Fatal("expected blocked OPTIONS after repeat PLAY")
					}
					if mode == "partial" {
						prefix := make([]byte, 4)
						if _, err := io.ReadFull(b, prefix); err != nil || string(prefix) != "OPTI" {
							t.Fatal(string(prefix), err)
						}
					}
					// Force cancellation to interrupt OPTIONS before Teardown stops the timer.
					cancel()
					synctest.Wait()
					if mode != "partial" && socket.closes.Load() != 0 {
						t.Fatal("closed before TEARDOWN")
					}
					wire := make(chan string, 1)
					if mode != "deadline" {
						go func() { <-ka; data, _ := io.ReadAll(b); wire <- string(data) }()
					}
					owner := NewReconnect(t.Context(), "", ReconnectOptions{})
					owner.client = c
					start := time.Now()
					for range 2 {
						err := owner.Close()
						if mode == "partial" {
							if !errors.Is(err, os.ErrDeadlineExceeded) {
								t.Fatalf("lost OPTIONS error: %v", err)
							}
						} else if err != nil {
							t.Fatal(err)
						}
					}
					if socket.closes.Load() != 1 {
						t.Fatalf("socket closed %d times", socket.closes.Load())
					}
					for _, ch := range []<-chan struct{}{ka, pb.done} {
						select {
						case <-ch:
						default:
							t.Fatal("worker survived Close")
						}
					}
					err := c.Teardown()
					switch mode {
					case "partial":
						if data := <-wire; data != "" || !errors.Is(err, os.ErrDeadlineExceeded) {
							t.Fatalf("appended %q, error %v", data, err)
						}
					case "zero":
						if data := <-wire; err != nil || !strings.HasPrefix(data, "TEARDOWN ") || strings.Count(data, "TEARDOWN ") != 1 || !strings.Contains(data, "Session: camera\r\n") {
							t.Fatalf("wire %q, error %v", data, err)
						}
					case "deadline":
						if elapsed := time.Since(start); elapsed != c.RtspTimeout || !errors.Is(err, os.ErrDeadlineExceeded) {
							t.Fatalf("elapsed %v, error %v", elapsed, err)
						}
					}
				})
			})
		}
	}
}
