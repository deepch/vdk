package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const handshakeSDP = "v=0\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\n"

func handshakeClient(t *testing.T, replies ...string) *Client {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	c := &Client{conn: &connWithTimeout{Conn: a}, requestUri: "rtsp://cam/live", RtspTimeout: time.Second}
	c.url, _ = url.Parse("rtsp://user:pass@cam/live")
	c.brconn = bufio.NewReader(c.conn)
	go func() {
		defer b.Close()
		r := textproto.NewReader(bufio.NewReader(b))
		for i, reply := range replies {
			if _, err := r.ReadLine(); err != nil {
				return
			}
			h, err := r.ReadMIMEHeader()
			if err != nil || h.Get("CSeq") != fmt.Sprint(i+1) {
				return
			}
			if i > 0 && strings.HasPrefix(replies[i-1], "RTSP/1.0 401 ") && h.Get("Authorization") != "Basic dXNlcjpwYXNz" {
				return
			}
			if _, err = b.Write([]byte(reply)); err != nil {
				return
			}
		}
	}()
	return c
}

func handshakeReply(status int, seq, headers, body string) string {
	return fmt.Sprintf("RTSP/1.0 %d Test\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", status, seq, headers, len(body), body)
}

func TestHandshakeStatus(t *testing.T) {
	for _, method := range []string{"OPTIONS", "DESCRIBE"} {
		t.Run(method, func(t *testing.T) {
			c := handshakeClient(t, handshakeReply(404, "1", "Session: wrong\r\n", handshakeSDP), handshakeReply(403, "2", "Session: wrong\r\n", handshakeSDP))
			var err error
			want, attempts := 404, 1
			if method == "OPTIONS" {
				err = c.Options()
			} else {
				_, err = c.Describe()
				want, attempts = 403, 2
			}
			if err == nil || c.stage != 0 || c.conn.session != "" || len(c.streams) != 0 || int(c.conn.cseq) != attempts {
				t.Fatalf("err=%v stage=%d session=%q seq=%d", err, c.stage, c.conn.session, c.conn.cseq)
			}
			var status *StatusError
			if !errors.As(err, &status) || status.Method != method || status.StatusCode != want {
				t.Fatal(err)
			}
		})
	}
}

func TestHandshakeCSeq(t *testing.T) {
	for _, header := range []string{"", "CSeq: invalid\r\n", "CSeq: 1\r\nCSeq: 2\r\n"} {
		c := handshakeClient(t, "RTSP/1.0 200 OK\r\n"+header+"Session: wrong\r\n\r\n")
		if err := c.Options(); err == nil || !strings.Contains(err.Error(), "CSeq") || c.stage != 0 || c.conn.session != "" {
			t.Errorf("%q: %v", header, err)
		}
	}
}

func TestHandshakeMatching(t *testing.T) {
	stale := handshakeReply(302, "9", "Location: %zz\r\nSession: wrong\r\n", "") + handshakeReply(401, "8", "WWW-Authenticate: Basic realm=\"test\"\r\n", "")
	c := handshakeClient(t, stale+handshakeReply(100, "1", "Session: wrong\r\n", "")+handshakeReply(204, "1", "", ""),
		handshakeReply(200, "1", "Session: wrong\r\n", "stale")+handshakeReply(201, "2", "Session: right\r\n", handshakeSDP))
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	streams, err := c.Describe()
	if err != nil || len(streams) != 1 || c.conn.session != "right" || c.authHeaders != nil || c.stage != stageDescribeDone {
		t.Fatalf("streams=%v err=%v session=%q", streams, err, c.conn.session)
	}
}

func TestHandshakeAuth(t *testing.T) {
	for _, options := range []bool{false, true} {
		c := handshakeClient(t, handshakeReply(401, "1", "WWW-Authenticate: Basic realm=\"test\"\r\nSession: wrong\r\n", ""), handshakeReply(200, "2", "", handshakeSDP))
		if options {
			if err := c.Options(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.Describe(); err != nil || c.conn.session != "" || c.conn.cseq != 2 {
			t.Fatalf("err=%v session=%q", err, c.conn.session)
		}
	}
}

func TestHandshakeDeadline(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &Client{conn: &connWithTimeout{Conn: a}, RtspTimeout: 30 * time.Millisecond}
	c.brconn = bufio.NewReader(c.conn)
	go func() {
		r := textproto.NewReader(bufio.NewReader(b))
		r.ReadLine()
		r.ReadMIMEHeader()
		for i := 0; i < 100; i++ {
			if _, err := fmt.Fprint(b, handshakeReply(100, "1", "", "")); err != nil {
				return
			}
			time.Sleep(3 * time.Millisecond)
		}
		b.Close()
	}()
	if err := c.Options(); !errors.Is(err, os.ErrDeadlineExceeded) || !c.conn.readLimit.IsZero() {
		t.Fatalf("deadline: %v", err)
	}
}

func TestHandshakeEmptyDescription(t *testing.T) {
	c := handshakeClient(t, handshakeReply(200, "1", "Session: wrong\r\n", ""))
	if _, err := c.Describe(); err == nil || c.stage != 0 || c.conn.session != "" {
		t.Fatalf("err=%v stage=%d session=%q", err, c.stage, c.conn.session)
	}
}

func TestHandshakeEarlyBlock(t *testing.T) {
	early := block(1, 8, true, 1, 0, []byte{1, 2, 3, 4})
	c := handshakeClient(t, string(early)+handshakeReply(200, "1", "", ""))
	c.streams = testClient().streams
	if err := c.Options(); err != nil || len(c.earlyBlocks) != 0 {
		t.Fatalf("err=%v queued=%d", err, len(c.earlyBlocks))
	}
}

func TestHandshakeRedirect(t *testing.T) {
	for _, options := range []bool{false, true} {
		t.Run(fmt.Sprintf("options=%v", options), func(t *testing.T) {
			replies := []string{fmt.Sprintf("200 OK\r\nContent-Length: %d\r\n\r\n%s", len(handshakeSDP), handshakeSDP)}
			if options {
				replies = append([]string{"200 OK\r\n\r\n"}, replies...)
			}
			base, requests := redirectServer(t, replies)
			uri := base + "/new"
			stale := handshakeReply(302, "9", "Location: %zz\r\nSession: wrong\r\n", "")
			c := handshakeClient(t, stale+handshakeReply(302, "1", "Location: "+uri+"\r\nSession: wrong\r\n", ""))
			defer c.Close()
			c.conn.session = "old"
			c.conn.sessionTimeout = time.Minute
			c.conn.sessionFrozen = true
			if options {
				if err := c.Options(); err != nil {
					t.Fatal(err)
				}
			}
			if streams, err := c.Describe(); err != nil || len(streams) != 1 || c.conn.session != "" {
				t.Fatalf("streams=%v err=%v session=%q", streams, err, c.conn.session)
			}
			if c.conn.sessionTimeout != 0 || c.conn.sessionFrozen {
				t.Fatal("stale session state")
			}
			for _, method := range []string{"OPTIONS", "DESCRIBE"} {
				if method == "OPTIONS" && !options {
					continue
				}
				req := <-requests
				if req.line != method+" "+uri+" RTSP/1.0" || req.header.Get("Session") != "" {
					t.Fatalf("unexpected request %v", req)
				}
			}
		})
	}
}

func TestHandshakeRejectedAuth(t *testing.T) {
	challenge := "WWW-Authenticate: Basic realm=\"test\"\r\n"
	c := handshakeClient(t, handshakeReply(401, "1", challenge, ""), handshakeReply(401, "2", challenge, handshakeSDP))
	_, err := c.Describe()
	var status *StatusError
	if !errors.As(err, &status) || status.StatusCode != 401 || c.stage != 0 || c.conn.cseq != 2 {
		t.Fatalf("err=%v stage=%d seq=%d", err, c.stage, c.conn.cseq)
	}
}

func TestHandshakeRedirectFailureStatus(t *testing.T) {
	for _, method := range []string{"OPTIONS", "DESCRIBE"} {
		t.Run(method, func(t *testing.T) {
			bad := fmt.Sprintf("403 Forbidden\r\nSession: wrong;timeout=42\r\nContent-Length: %d\r\n\r\n%s", len(handshakeSDP), handshakeSDP)
			base, requests := redirectServer(t, []string{moved("/next")}, []string{bad, bad})
			c := redirectDial(t, base)
			var err error
			want := 2
			if method == "OPTIONS" {
				err = c.Options()
			} else {
				_, err = c.Describe()
				want++
			}
			var status *StatusError
			if !errors.As(err, &status) || status.Method != method || status.StatusCode != 403 || len(requests) != want {
				t.Fatalf("err=%v requests=%d", err, len(requests))
			}
			if c.stage != 0 || len(c.streams) != 0 || c.conn.session != "" || c.conn.sessionTimeout != 0 {
				t.Fatal("failed response applied")
			}
		})
	}
}

func TestHandshakeRedirectDescribeAuthBudget(t *testing.T) {
	const challenge = "401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"test\"\r\n\r\n"
	ok := fmt.Sprintf("200 OK\r\nContent-Length: %d\r\n\r\n%s", len(handshakeSDP), handshakeSDP)
	// A 302 on the authenticated retry must still be followed. The new
	// target gets one fresh challenge and cannot extend the retry budget.
	base, requests := redirectServer(t, []string{challenge, moved("/next")}, []string{challenge, challenge, ok})
	c := redirectDial(t, base)
	_, err := c.Describe()
	var status *StatusError
	if !errors.As(err, &status) || status.StatusCode != 401 || c.stage != 0 || len(requests) != 4 {
		t.Fatalf("err=%v stage=%d requests=%d", err, c.stage, len(requests))
	}
	for i := range 4 {
		req := <-requests
		if (req.header.Get("Authorization") != "") != (i%2 == 1) {
			t.Fatalf("unexpected authorization on request %d", i+1)
		}
	}
}
