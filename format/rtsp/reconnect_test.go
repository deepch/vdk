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
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

const reconnectAudio = "m=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=control:a\r\n"
const reconnectVideo = "m=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:v\r\n"

// Accept sessions serially so that a leaked connection stalls the next attempt.
func reconnectServer(t *testing.T, serve func(net.Conn, int)) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(4 * time.Second))
			serve(c, int(count.Add(1)))
			c.Close()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("server still waiting for client shutdown")
		}
	})
	return "rtsp://" + l.Addr().String() + "/live", &count
}

func reconnectMedia(c net.Conn, tracks string, packets ...[]byte) {
	r := textproto.NewReader(bufio.NewReader(c))
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		h, err := r.ReadMIMEHeader()
		if err != nil {
			return
		}
		method := strings.Fields(line)[0]
		body := ""
		if method == "DESCRIBE" {
			body = "v=0\r\n" + tracks
		}
		fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: 42\r\nContent-Length: %d\r\n\r\n%s", h.Get("CSeq"), len(body), body)
		if method == "PLAY" {
			for _, p := range packets {
				c.Write(p)
			}
			return
		}
	}
}

func TestReconnectReplay(t *testing.T) {
	uri, count := reconnectServer(t, func(c net.Conn, n int) {
		tracks, v, a := reconnectVideo+reconnectAudio, 0, 1
		if n == 2 {
			tracks, v, a = reconnectAudio+reconnectVideo, 1, 0
		}
		reconnectMedia(c, tracks,
			block(a, 8, true, 1, 0, []byte{9}),
			block(v, 96, false, 1, 0, udpTestSPS), block(v, 96, false, 2, 0, udpTestPPS),
			block(v, 96, true, 3, 0, pSlice), block(v, 96, true, 4, 3600, idrSlice1),
			block(a, 8, true, 2, 320, []byte{7}), block(v, 96, true, 5, 7200, pSlice))
	})
	calls := 0
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond, SelectTracks: func(m []sdp.Media) ([]int, error) {
		calls++
		if m[0].Control == "v" {
			return []int{1, 0}, nil
		}
		return []int{0, 1}, nil
	}})
	defer r.Close()
	codecs, err := r.Streams()
	if err != nil || len(codecs) != 2 || codecs[1].Type() != av.H264 {
		t.Fatal(codecs, err)
	}
	var last time.Duration
	for n := 0; n < 2; n++ {
		key, err := r.ReadPacket()
		if err != nil || key.Idx != 1 || !key.IsKeyFrame || n > 0 && key.Time <= last {
			t.Fatal(key, err)
		}
		a, err := r.ReadPacket()
		if err != nil || a.Idx != 0 || a.Data[0] != 7 || a.Time != key.Time {
			t.Fatal(a, err)
		}
		p, err := r.ReadPacket()
		if err != nil || p.Time-key.Time != 40*time.Millisecond {
			t.Fatal(p, err)
		}
		last = p.Time
	}
	if calls != 2 || count.Load() != 2 {
		t.Fatal(calls, count.Load())
	}
}

func TestReconnectAudio(t *testing.T) {
	uri, count := reconnectServer(t, func(c net.Conn, n int) {
		tracks := reconnectAudio
		if n == 3 {
			tracks = strings.ReplaceAll(tracks, "control:a", "control:b")
		}
		reconnectMedia(c, tracks, block(0, 8, true, 1, 0, []byte{byte(n)}))
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond})
	defer r.Close()
	for i := 1; i <= 2; i++ {
		p, err := r.ReadPacket()
		if err != nil || p.Duration != 125*time.Microsecond || p.Data[0] != byte(i) || i == 2 && p.Time <= 0 {
			t.Fatal(p, err)
		}
	}
	if _, err := r.ReadPacket(); !errors.Is(err, ErrTracksChanged) || count.Load() != 3 {
		t.Fatal(err, count.Load())
	}
}

func TestReconnectLimit(t *testing.T) {
	uri, count := reconnectServer(t, func(c net.Conn, n int) { reconnectMedia(c, reconnectAudio) })
	r := NewReconnect(t.Context(), uri, ReconnectOptions{MaxRetries: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond})
	defer r.Close()
	for range 2 {
		if _, err := r.ReadPacket(); !errors.Is(err, io.EOF) || count.Load() != 3 {
			t.Fatal(err, count.Load())
		}
	}
}

func TestReconnectCancel(t *testing.T) {
	for _, mode := range []string{"tls", "read", "delay", "udp"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := make(chan struct{})
			var uri string
			if mode == "udp" {
				uri, _ = udpOnlyServer(t, 0)
			} else {
				uri, _ = reconnectServer(t, func(c net.Conn, n int) {
					if mode == "delay" {
						reconnectMedia(c, reconnectAudio)
						close(ready)
						return
					}
					close(ready)
					io.Copy(io.Discard, c)
				})
			}
			if mode == "tls" {
				uri = strings.Replace(uri, "rtsp:", "rtsps:", 1)
			}
			r := NewReconnect(ctx, uri, ReconnectOptions{InitialDelay: time.Hour, MaxDelay: time.Hour})
			defer r.Close()
			if mode == "udp" {
				if _, err := r.Streams(); err != nil {
					t.Fatal(err)
				}
				close(ready)
			}
			result := make(chan error, 1)
			go func() { _, err := r.ReadPacket(); result <- err }()
			select {
			case <-ready:
			case <-time.After(time.Second):
				t.Fatal("no session")
			}
			time.Sleep(20 * time.Millisecond)
			if mode == "read" {
				go r.Close()
			} else {
				cancel()
			}
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancellation stalled")
			}
		})
	}
}

func TestReconnectCodecChange(t *testing.T) {
	uri, count := reconnectServer(t, func(c net.Conn, n int) {
		tracks := reconnectAudio
		if n > 1 {
			tracks = "m=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\n"
		}
		reconnectMedia(c, tracks)
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond})
	defer r.Close()
	if _, err := r.ReadPacket(); !errors.Is(err, ErrTracksChanged) || count.Load() != 2 {
		t.Fatal(err, count.Load())
	}
}

func TestReconnectTerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		idx  []int
	}{
		{"PLAY", nil}, {"empty", []int{}}, {"negative", []int{-1}}, {"duplicate", []int{0, 0}}, {"missing", []int{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri, count := reconnectServer(t, func(c net.Conn, n int) { servePlayResponse(c, 455) })
			o := ReconnectOptions{InitialDelay: time.Millisecond}
			if tc.idx != nil {
				o.SelectTracks = func([]sdp.Media) ([]int, error) { return tc.idx, nil }
			}
			r := NewReconnect(t.Context(), uri, o)
			defer r.Close()
			_, err := r.Streams()
			if err == nil || count.Load() != 1 || tc.idx == nil && !strings.Contains(err.Error(), "455") {
				t.Fatal(err, count.Load())
			}
		})
	}
}

func TestReconnectIdleCancel(t *testing.T) {
	closed := make(chan struct{})
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		reconnectMedia(c, reconnectAudio)
		io.Copy(io.Discard, c)
		close(closed)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := NewReconnect(ctx, uri, ReconnectOptions{})
	defer r.Close()
	if _, err := r.Streams(); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("idle socket leaked")
	}
	if _, err := r.ReadPacket(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReconnectUDPTimeout(t *testing.T) {
	uri, count := reconnectServer(t, func(c net.Conn, n int) {
		reconnectMedia(c, reconnectAudio)
		io.Copy(io.Discard, c)
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{TransportUDP: true, Timeout: 100 * time.Millisecond, MaxRetries: 1, InitialDelay: time.Millisecond})
	defer r.Close()
	var timeout udpTimeout
	if _, err := r.ReadPacket(); !errors.As(err, &timeout) || count.Load() != 2 {
		t.Fatal(err, count.Load())
	}
}

func TestReconnectBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewReconnect(t.Context(), "", ReconnectOptions{InitialDelay: time.Second, MaxDelay: 3 * time.Second})
		defer r.Close()
		for _, want := range []time.Duration{1, 2, 3, 3} {
			start := time.Now()
			r.waitRetry()
			if d := time.Since(start); d != want*time.Second {
				t.Fatalf("delay %v, want %vs", d, want)
			}
		}
	})
}

func TestReconnectPreCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := NewReconnect(ctx, "bad URI", ReconnectOptions{})
	defer r.Close()
	if _, err := r.Streams(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
