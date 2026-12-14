package rtsp

import (
	"bufio"
	"fmt"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSessionSetup(t *testing.T) {
	const body = "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=control:b\r\n"
	responses := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Length: %d\r\n\r\n%s", len(body), body) +
		"RTSP/1.0 200 OK\r\nCSeq: 2\r\nSession: abc ;timeout=20\r\n\r\n" +
		"RTSP/1.0 200 OK\r\nCSeq: 3\r\nSession: abc;timeout=8\r\n\r\n" +
		"RTSP/1.0 200 OK\r\nCSeq: 4\r\nSession: abc\r\n\r\n"
	rec := new(setupRecorder)
	c := Client{requestUri: "rtsp://cam/live", conn: &connWithTimeout{Conn: rec}, brconn: bufio.NewReader(strings.NewReader(responses))}
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.Setup([]int{0, 1}); err != nil {
		t.Fatal(err)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	// Replies processed by the control reader after PLAY cannot renegotiate the interval.
	if err := c.handleResp(&Response{StatusCode: 200, Headers: textproto.MIMEHeader{"Session": {"abc;timeout=60"}}}); err != nil {
		t.Fatal(err)
	}
	if got := c.keepAliveInterval(); got != 4*time.Second {
		t.Fatalf("interval after PLAY = %v, want 4s", got)
	}
	c.rtpKeepaliveTimer = time.Now().Add(-5 * time.Second)
	if err := c.SendRtpKeepalive(); err != nil {
		t.Fatal(err)
	}
	got := rec.requests.String()
	if strings.Count(got, "\r\nSession: abc\r\n") != 3 || !strings.Contains(got, "OPTIONS ") {
		t.Fatalf("expected bare ID on second SETUP, PLAY and OPTIONS, got %q", got)
	}
}

func TestSessionRejected(t *testing.T) {
	for _, status := range []int{100, 461, 500} {
		c := new(Client)
		if err := c.handleResp(&Response{StatusCode: status, Headers: textproto.MIMEHeader{"Session": {"wrong;timeout=1"}}}); err != nil {
			t.Fatal(err)
		}
		if c.session != "" {
			t.Errorf("status %d set session %q", status, c.session)
		}
	}
}

func TestSessionInterval(t *testing.T) {
	for _, tc := range []struct {
		header, id string
		tcp, udp   time.Duration
	}{
		{"", "", 0, 25 * time.Second},
		{";timeout=8", "", 0, 25 * time.Second},
		{"abc", "abc", 0, 25 * time.Second},
		{" abc ; other=1; TiMeOuT = 1 ; x=y", "abc", 500 * time.Millisecond, 500 * time.Millisecond},
		{"abc;timeout=90", "abc", 45 * time.Second, 25 * time.Second},
	} {
		t.Run(tc.header, func(t *testing.T) {
			c := new(Client)
			c.updateSession(tc.header)
			if c.session != tc.id || c.keepAliveInterval() != tc.tcp {
				t.Fatalf("TCP got %q, %v", c.session, c.keepAliveInterval())
			}
			c.udp = new(udpTransport)
			if got := c.keepAliveInterval(); got != tc.udp {
				t.Fatalf("UDP got %v, want %v", got, tc.udp)
			}
			c.RtpKeepAliveTimeout = time.Minute
			if got := c.keepAliveInterval(); got != time.Minute {
				t.Fatalf("explicit UDP period %v", got)
			}
			c.udp = nil
			if got := c.keepAliveInterval(); got != time.Minute {
				t.Fatalf("explicit TCP period %v", got)
			}
		})
	}
}

func TestSessionInvalidTimeout(t *testing.T) {
	for _, header := range []string{"abc", "abc;timeout", "abc;timeout=", "abc;timeout=0", "abc;timeout=-1", "abc;timeout=1.5", "abc;timeout=5s", "abc;timeout=9223372037", "abc;timeout=18446744073709551616"} {
		c := new(Client)
		c.updateSession(header)
		if c.session != "abc" || c.sessionTimeout != 0 {
			t.Errorf("%q: got %q, %v", header, c.session, c.sessionTimeout)
		}
		c.updateSession("abc;timeout=12")
		c.updateSession(header)
		c.updateSession("other;timeout=2")
		if c.session != "abc" || c.sessionTimeout != 12*time.Second {
			t.Errorf("%q changed negotiated session to %q, %v", header, c.session, c.sessionTimeout)
		}
	}
}
