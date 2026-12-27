package rtmp

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av/avutil"
)

func TestAdapterLifetime(t *testing.T) {
	for _, mode := range []string{"play", "publish"} {
		t.Run(mode, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()
			uri := "rtmp://" + addr + "/app/test"
			var h avutil.RegisterHandler
			Handler(&h)
			ready := make(chan io.Closer, 1)
			go func() {
				var c io.Closer
				var err error
				if mode == "play" {
					_, c, err = h.ServerMuxer(uri)
				} else {
					_, c, err = h.ServerDemuxer(uri)
				}
				if err != nil {
					t.Error(err)
				}
				ready <- c
			}()
			deadline := time.Now().Add(4 * time.Second)
			var idle net.Conn
			for time.Now().Before(deadline) {
				idle, err = net.DialTimeout("tcp", addr, time.Second)
				if err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer idle.Close()
			c, err := Dial(uri)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.NetConn().SetDeadline(deadline)
			flags := prepareReading
			if mode == "publish" {
				flags = prepareWriting
			}
			if err := c.prepare(stageCommandDone, flags); err != nil {
				t.Fatal(err)
			}
			var server io.Closer
			select {
			case server = <-ready:
			case <-time.After(time.Second):
				t.Fatal("handshake stalled")
			}
			if server == nil {
				t.Fatal("missing connection")
			}
			done := make(chan error, 16)
			for i := 0; i < 16; i++ {
				go func() { done <- server.Close() }()
			}
			for i := 0; i < 16; i++ {
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(time.Second):
					t.Error("Close blocked")
					i = 16
				}
			}
			for _, socket := range []net.Conn{idle, c.NetConn()} {
				socket.SetReadDeadline(time.Now().Add(time.Second))
				if _, err := io.Copy(io.Discard, socket); err != nil {
					if e, ok := err.(net.Error); ok && e.Timeout() {
						t.Error("socket still open")
					}
				}
			}
			again, err := net.Listen("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			again.Close()
		})
	}
}
