package rtsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestReconnectShutdown(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, cancelParent := range []bool{false, true} {
			t.Run(fmt.Sprintf("udp=%v/cancel=%v", udp, cancelParent), func(t *testing.T) {
				wire := make(chan string, 2)
				options := make(chan struct{}, 1)
				uri, count := reconnectServer(t, func(c net.Conn, n int) {
					if n == 1 {
						return
					} // Fail the first handshake and exercise a replacement session.
					reconnectMedia(c, reconnectAudio)
					reader := textproto.NewReader(bufio.NewReader(c))
					line, err := reader.ReadLine()
					if err != nil || !strings.HasPrefix(line, "OPTIONS ") {
						return
					}
					h, err := reader.ReadMIMEHeader()
					if err != nil || h.Get("Session") != "42" {
						return
					}
					options <- struct{}{}
					data, _ := io.ReadAll(reader.R)
					wire <- string(data)
				})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := NewReconnect(ctx, uri, ReconnectOptions{KeepAlive: time.Millisecond, TransportUDP: udp, InitialDelay: time.Millisecond, Timeout: time.Minute})
				defer r.Close()
				if _, err := r.Streams(); err != nil {
					t.Fatal(err)
				}
				c := r.client
				pb, ka := c.conn.playback.Load(), c.conn.keepalive.done
				if pb == nil || ka == nil {
					t.Fatal("missing playback or keepalive worker")
				}
				done := make(chan error, 1)
				go func() { _, err := r.ReadPacket(); done <- err }()
				select {
				case <-options:
				case <-time.After(time.Second):
					t.Fatal("no keepalive OPTIONS")
				}
				if cancelParent {
					cancel()
				}
				closed := make(chan error, 4)
				for range cap(closed) {
					go func() { closed <- r.Close() }()
				}
				timeout := time.After(2 * time.Second)
				for range cap(closed) {
					select {
					case err := <-closed:
						if err != nil {
							t.Fatal(err)
						}
					case <-timeout:
						t.Fatal("Close stalled")
					}
				}
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case <-timeout:
					t.Fatal("read stalled")
				}
				select {
				case data := <-wire:
					if strings.Count(data, "TEARDOWN ") != 1 || !strings.Contains(data, "Session: 42\r\n") {
						t.Fatalf("shutdown wire %q", data)
					}
				case <-timeout:
					t.Fatal("transport still open")
				}
				drained := make(chan struct{})
				go func() {
					<-pb.done
					<-ka
					c.conn.readers.Wait()
					if c.udp != nil {
						c.udp.wg.Wait()
					}
					close(drained)
				}()
				select {
				case <-drained:
				case <-timeout:
					t.Fatal("reader goroutines still running")
				}
				if _, err := r.Streams(); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if _, err := r.ReadPacket(); !errors.Is(err, context.Canceled) || count.Load() != 2 {
					t.Fatal(err, count.Load())
				}
			})
		}
	}
}

func TestReconnectStopDuringRetry(t *testing.T) {
	for _, mode := range []string{"dial", "backoff", "redirect"} {
		for _, parent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cancel=%v", mode, parent), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				ready := make(chan struct{}, 4)
				var target string
				if mode == "redirect" {
					target, _ = reconnectServer(t, func(c net.Conn, n int) { ready <- struct{}{}; io.Copy(io.Discard, c) })
				}
				uri, count := reconnectServer(t, func(c net.Conn, n int) {
					if n == 1 {
						return
					}
					switch mode {
					case "redirect":
						reconnectReply(c, "OPTIONS", "302 Found", "Location: "+strings.Replace(target, "rtsp:", "rtsps:", 1)+"\r\n")
					case "backoff":
						c.Close()
						ready <- struct{}{}
					default:
						ready <- struct{}{}
						io.Copy(io.Discard, c)
					}
				})
				delay := time.Millisecond
				if mode == "backoff" {
					delay = 50 * time.Millisecond
				}
				r := NewReconnect(ctx, uri, ReconnectOptions{InitialDelay: delay, Timeout: time.Minute})
				defer r.Close()
				done := make(chan error, 1)
				go func() { _, err := r.ReadPacket(); done <- err }()
				select {
				case <-ready:
				case <-time.After(time.Second):
					t.Fatal("no retry")
				}
				if mode == "backoff" {
					time.Sleep(10 * time.Millisecond)
				}
				if parent {
					cancel()
				} else {
					go r.Close()
				}
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("retry still active")
				}
				if err := r.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := r.ReadPacket(); !errors.Is(err, context.Canceled) || count.Load() != 2 {
					t.Fatal(err, count.Load())
				}
			})
		}
	}
}

func TestReconnectUDPContextDeadline(t *testing.T) {
	uri, _ := udpOnlyServer(t, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	r := NewReconnect(ctx, uri, ReconnectOptions{Timeout: time.Minute})
	if _, err := r.Streams(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := r.ReadPacket(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UDP reader ignored context deadline")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}
