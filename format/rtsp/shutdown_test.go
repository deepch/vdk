package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func shutdownClient(t *testing.T) (*Client, net.Conn) {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	c := &Client{conn: &connWithTimeout{Conn: a, session: "42"}, requestUri: "rtsp://cam/live"}
	c.brconn = bufio.NewReader(c.conn)
	return c, b
}

func TestShutdownRequests(t *testing.T) {
	for _, mode := range []string{"close", "explicit", "concurrent", "no session"} {
		t.Run(mode, func(t *testing.T) {
			c, b := shutdownClient(t)
			if mode == "no session" {
				c.conn.session = ""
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

// A 401 can pass poll's stopping check just before Close starts TEARDOWN.
// Let the UDP control reader parse a challenge while the peer drains the
// outgoing request without answering it.
func TestShutdownUDPChallenge(t *testing.T) {
	const challenge = "RTSP/1.0 401 Unauthorized\r\nCSeq: 1\r\nWWW-Authenticate: Digest realm=\"cam\", nonce=\"test\"\r\n\r\n"
	for range 32 {
		c, peer := shutdownClient(t)
		c.url = &url.URL{User: url.UserPassword("viewer", "test")}
		c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
		if err := c.startKeepalive(); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(peer, challenge); err != nil {
			t.Fatal(err)
		}
		wire := make(chan string, 1)
		go func() { data, _ := io.ReadAll(peer); wire <- string(data) }()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if got := <-wire; !strings.HasPrefix(got, "TEARDOWN rtsp://cam/live RTSP/1.0\r\n") {
			t.Fatalf("request = %q", got)
		}
	}
}

func TestShutdownAfterRedirect(t *testing.T) {
	const body = "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\n"
	target, requests := redirectServer(t, []string{
		fmt.Sprintf("200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body),
		"200 OK\r\nSession: current;timeout=60\r\n\r\n",
		"200 OK\r\n\r\n",
	})
	source, old := redirectServer(t, []string{moved(target + "/new"), "200 OK\r\n\r\n"})
	c := redirectDial(t, source)
	c.conn.session = "previous"
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.SetupAll(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	<-old // initial DESCRIBE
	if req, ok := <-old; ok {
		t.Fatalf("request to retired transport: %s", req.line)
	}
	<-requests // redirected DESCRIBE
	<-requests // SETUP
	req := <-requests
	if req.line != "TEARDOWN "+target+"/new RTSP/1.0" || req.header.Get("Session") != "current" || req.header.Get("CSeq") != "4" {
		t.Fatalf("unexpected final request: %+v", req)
	}
}

// Reading PLAY gives the peer a point to cancel without synchronizing with
// the client's processing of the final response. A copy can own Close too.
func TestShutdownDuringPlay(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(fmt.Sprintf("udp=%t", udp), func(t *testing.T) {
			c, peer := shutdownClient(t)
			closer := c
			if udp {
				c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
				// A copy must see a Session negotiated after it was created.
				c.conn.session = ""
				var err error
				closer, err = c.HandleCodecDataChange()
				if err != nil {
					t.Fatal(err)
				}
				c.updateSession("42;timeout=12")
			}
			c.stage = stageSetupDone
			c.brconn = bufio.NewReader(strings.NewReader("RTSP/1.0 200 OK\r\nCSeq: 1\r\nSession: 42;timeout=8\r\n\r\n"))
			played := make(chan error, 1)
			go func() { played <- c.Play() }()
			r := bufio.NewReader(peer)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if line == "\r\n" {
					break
				}
			}
			wire := make(chan string, 1)
			go func() { b, _ := io.ReadAll(r); wire <- string(b) }()
			if err := closer.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-played; err != nil && !errors.Is(err, net.ErrClosed) {
				t.Fatal(err)
			}
			if got := <-wire; got != "TEARDOWN rtsp://cam/live RTSP/1.0\r\nCSeq: 2\r\nSession: 42\r\n\r\n" {
				t.Fatalf("request = %q", got)
			}
		})
	}
}
