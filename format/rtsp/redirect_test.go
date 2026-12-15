package rtsp

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

type redirectRequest struct {
	line   string
	header textproto.MIMEHeader
}

// Each inner slice scripts one connection, one response per request.
func redirectServer(t *testing.T, scripts ...[]string) (string, <-chan redirectRequest) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	requests := make(chan redirectRequest, 16)
	go func() {
		defer close(requests)
		for _, script := range scripts {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(5 * time.Second))
			r := textproto.NewReader(bufio.NewReader(c))
			for _, reply := range script {
				line, err := r.ReadLine()
				if err != nil {
					break
				}
				h, err := r.ReadMIMEHeader()
				if err != nil {
					break
				}
				requests <- redirectRequest{line, h}
				status, rest, _ := strings.Cut(reply, "\r\n")
				fmt.Fprintf(c, "RTSP/1.0 %s\r\nCSeq: %s\r\n%s", status, h.Get("CSeq"), rest)
			}
			c.Close()
		}
	}()
	return "rtsp://" + l.Addr().String(), requests
}

func redirectDial(t *testing.T, base string) *Client {
	t.Helper()
	c, err := DialTimeout(strings.Replace(base, "://", "://alice:secret@", 1)+"/live", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.RtspTimeout = 2 * time.Second
	return c
}

func moved(location string) string {
	return "302 Found\r\nLocation: " + location + "\r\nSession: ignored\r\n\r\n"
}

func TestRedirectDescribe(t *testing.T) {
	const body = "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\n"
	target, requests := redirectServer(t, []string{fmt.Sprintf("200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body), "200 OK\r\nSession: new\r\n\r\n"})
	source, original := redirectServer(t, []string{
		"401 Unauthorized\r\nWWW-Authenticate: Digest realm=\"cam\", nonce=\"test\", qop=auth\r\n\r\n",
		moved(target + "/new"),
	})
	c := redirectDial(t, source)
	c.Headers = []string{"Cookie: secret", "X-Camera-Key: secret"}
	c.conn.session = "old"
	old := c.conn
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	<-original
	if req := <-original; !strings.HasPrefix(req.header.Get("Authorization"), "Digest ") {
		t.Fatal(req)
	}
	if c.url.String() != target+"/new" || c.requestUri != target+"/new" || c.conn.session != "" {
		t.Fatal("stale URL or session")
	}
	if _, err := old.Write([]byte("x")); err == nil {
		t.Fatal("old connection still open")
	}
	if err := c.SetupAll(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"DESCRIBE " + target + "/new", "SETUP " + target + "/new/a"} {
		req := <-requests
		if req.line != want+" RTSP/1.0" {
			t.Fatalf("got %q", req.line)
		}
		for _, key := range []string{"Cookie", "X-Camera-Key", "Authorization", "Session"} {
			if req.header.Get(key) != "" {
				t.Errorf("forwarded %s", key)
			}
		}
	}
}

func TestRedirectLimit(t *testing.T) {
	for _, n := range []int{5, 6} {
		scripts := make([][]string, n+1)
		for i := range n {
			scripts[i] = []string{moved("/live")}
		}
		scripts[n] = []string{"200 OK\r\n\r\n"}
		base, requests := redirectServer(t, scripts...)
		c := redirectDial(t, base)
		err := c.Options()
		if n == 5 && err != nil || n == 6 && (err == nil || !strings.Contains(err.Error(), "redirect")) {
			t.Fatalf("%d redirects: %v", n, err)
		}
		if len(requests) != 6 {
			t.Fatalf("sent %d requests", len(requests))
		}
	}
}

func TestRedirectSameOriginAuth(t *testing.T) {
	base, requests := redirectServer(t, []string{moved("next")}, []string{"401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"cam\"\r\n\r\n", "200 OK\r\nContent-Length: 5\r\n\r\nv=0\r\n"})
	c := redirectDial(t, base)
	c.Headers = []string{"X-Camera: camera"}
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	<-requests
	first, last := <-requests, <-requests
	if first.line != "DESCRIBE "+base+"/next RTSP/1.0" || last.header.Get("Authorization") == "" || last.header.Get("X-Camera") != "camera" {
		t.Fatal("missing same-origin retry")
	}
}

func TestRedirectInvalid(t *testing.T) {
	for _, location := range []string{"", "%zzsecret", "http://secret", "rtsp://secret@127.0.0.1:1", "rtsp://127.0.0.1:1/path"} {
		base, _ := redirectServer(t, []string{moved(location)})
		c := redirectDial(t, base)
		old := c.conn
		if err := c.Options(); err == nil || strings.Contains(err.Error(), "secret") || c.conn != old || c.conn.session != "" {
			t.Fatalf("unexpected redirect result: %v", err)
		}
	}
}

func TestRedirectTLS(t *testing.T) {
	addr, roots := tlsServer(t)
	base, _ := redirectServer(t, []string{moved("rtsps://" + addr + "/next")})
	cfg := &tls.Config{RootCAs: roots, ServerName: "old.invalid"}
	c, err := DialTLSTimeout(base, 2*time.Second, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.RtspTimeout = 2 * time.Second
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.conn.Conn.(*tls.Conn); !ok || cfg.ServerName != "old.invalid" {
		t.Fatal("TLS not preserved")
	}
}

func TestRedirectOutsideHandshake(t *testing.T) {
	for _, raw := range []bool{true, false} {
		base, _ := redirectServer(t, []string{moved("/next")})
		c := redirectDial(t, base)
		old := c.conn
		if raw {
			if err := c.WriteRequest(Request{Method: "OPTIONS", Uri: c.requestUri}); err != nil {
				t.Fatal(err)
			}
			if res, err := c.ReadResponse(); err != nil || res.StatusCode != 302 {
				t.Fatalf("raw response: %d %v", res.StatusCode, err)
			}
		} else {
			c.stage = stageSetupDone
			if err := c.Options(); err == nil {
				t.Fatal("followed redirect after SETUP")
			}
		}
		if c.conn != old || c.conn.session != "" {
			t.Fatal("unexpected response side effects")
		}
	}
}

func TestRedirectNoDowngrade(t *testing.T) {
	base, _ := redirectServer(t, []string{moved("rtsp://127.0.0.1:1/unsafe")})
	c := redirectDial(t, base)
	c.url.Scheme = "rtsps"
	if err := c.Options(); err == nil || !strings.Contains(err.Error(), "invalid redirect target") {
		t.Fatalf("expected TLS downgrade rejection, got %v", err)
	}
}

func TestRedirectCrossOriginChallenge(t *testing.T) {
	target, requests := redirectServer(t, []string{"401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"cam\"\r\n\r\n", "200 OK\r\n\r\n"})
	base, _ := redirectServer(t, []string{moved(target + "/new")})
	c := redirectDial(t, base)
	if _, err := c.Describe(); err == nil {
		t.Fatal("expected authentication failure")
	}
	if len(requests) != 1 || (<-requests).header.Get("Authorization") != "" || c.url.User != nil {
		t.Fatal("credentials crossed origin")
	}
}
