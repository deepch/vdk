package rtsp

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func shutdownClient(t *testing.T) (*Client, net.Conn) {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	c := &Client{conn: &connWithTimeout{Conn: a}, requestUri: "rtsp://cam/live", session: "42"}
	c.brconn = bufio.NewReader(c.conn)
	return c, b
}

func TestShutdownRequests(t *testing.T) {
	for _, mode := range []string{"close", "explicit", "concurrent", "no session"} {
		t.Run(mode, func(t *testing.T) {
			c, b := shutdownClient(t)
			if mode == "no session" {
				c.session = ""
			}
			clone, err := c.HandleCodecDataChange()
			if err != nil {
				t.Fatal(err)
			}
			wire := make(chan string, 1)
			go func() { data, _ := io.ReadAll(b); wire <- string(data) }()
			if err := clone.WriteRequest(Request{Method: "OPTIONS", Uri: "*"}); err != nil {
				t.Fatal(err)
			}
			if mode == "explicit" {
				for range 2 {
					if err := c.Teardown(); err != nil {
						t.Fatal(err)
					}
				}
			}
			errs := make(chan error, 16)
			for i := range cap(errs) {
				go func() {
					if mode == "concurrent" && i%2 == 1 {
						errs <- clone.Teardown()
					} else if i%4 == 0 {
						errs <- clone.Close()
					} else {
						errs <- c.Close()
					}
				}()
			}
			for range cap(errs) {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
			want := "OPTIONS * RTSP/1.0\r\nCSeq: 1\r\n\r\n"
			if mode != "no session" {
				want += "TEARDOWN rtsp://cam/live RTSP/1.0\r\nCSeq: 2\r\nSession: 42\r\n\r\n"
			}
			if got := <-wire; got != want {
				t.Fatalf("wire = %q, want %q", got, want)
			}
		})
	}
}

func TestShutdownBlocked(t *testing.T) {
	for _, method := range []string{"TEARDOWN", "OPTIONS"} {
		t.Run(method, func(t *testing.T) {
			c, b := shutdownClient(t)
			done := make(chan error, 1)
			go func() {
				if method == "OPTIONS" {
					done <- c.WriteRequest(Request{Method: method, Uri: "*"})
				} else {
					done <- c.Teardown()
				}
			}()
			// Read a prefix so the writer is inside Write with the lock held.
			if _, err := io.ReadFull(b, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			closed := make(chan error, 1)
			go func() { closed <- c.Close() }()
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("Close blocked")
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("blocked write succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("writer blocked")
			}
		})
	}
}

func TestShutdownUDP(t *testing.T) {
	url, _ := udpOnlyServer(t, 0)
	c, err := DialTimeout(url, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Streams(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.ReadPacket(); done <- err }()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected read error")
		}
	case <-time.After(time.Second):
		t.Fatal("UDP reader blocked")
	}
}

func TestShutdownTCPReader(t *testing.T) {
	c, b := shutdownClient(t)
	c.stage = stageCodecDataDone
	done := make(chan error, 1)
	go func() { _, err := c.ReadPacket(); done <- err }()
	// Ensure ReadPacket owns the reader before Close sends TEARDOWN.
	if _, err := b.Write([]byte("RTSP/")); err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, b)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected read error")
		}
	case <-time.After(time.Second):
		t.Fatal("TCP reader blocked")
	}
}

func TestShutdownTeardownError(t *testing.T) {
	c, _ := shutdownClient(t)
	c.RtspTimeout = 40 * time.Millisecond
	start := time.Now()
	err := c.Teardown()
	if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("Teardown took %v, error %v", time.Since(start), err)
	}
	if got := c.Teardown(); got != err {
		t.Fatalf("second Teardown returned %v, want cached %v", got, err)
	}
	if err := c.WriteRequest(Request{Method: "OPTIONS", Uri: "*"}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("late OPTIONS: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
