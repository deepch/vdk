package rtsp

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSessionSetup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const body = "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=control:b\r\n"
		responses := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Length: %d\r\n\r\n%s", len(body), body) +
			"RTSP/1.0 200 OK\r\nCSeq: 2\r\nSession: abc ;timeout=20\r\n\r\n" +
			"RTSP/1.0 200 OK\r\nCSeq: 3\r\nSession: abc;timeout=8\r\n\r\n" +
			"RTSP/1.0 200 OK\r\nCSeq: 4\r\nSession: abc\r\n\r\n"
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		rec := &setupRecorder{Conn: a}
		c := Client{requestUri: "rtsp://cam/live", conn: &connWithTimeout{Conn: rec}, brconn: bufio.NewReader(io.MultiReader(strings.NewReader(responses), a))}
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
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if err := c.SendRtpKeepalive(); err != nil {
			t.Fatal(err)
		}
		got := rec.requests.String()
		if strings.Count(got, "\r\nSession: abc\r\n") != 3 || !strings.Contains(got, "OPTIONS ") {
			t.Fatalf("expected bare ID on second SETUP, PLAY and OPTIONS, got %q", got)
		}
	})
}

func TestSessionRejected(t *testing.T) {
	for _, status := range []int{100, 461, 500} {
		c := &Client{conn: &connWithTimeout{}}
		if err := c.handleResp(&Response{StatusCode: status, Headers: textproto.MIMEHeader{"Session": {"wrong;timeout=1"}}}); err != nil {
			t.Fatal(err)
		}
		if c.conn.session != "" {
			t.Errorf("status %d set session %q", status, c.conn.session)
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
			c := &Client{conn: &connWithTimeout{}}
			c.updateSession(tc.header)
			if c.conn.session != tc.id || c.keepAliveInterval() != tc.tcp {
				t.Fatalf("TCP got %q, %v", c.conn.session, c.keepAliveInterval())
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
		c := &Client{conn: &connWithTimeout{}}
		c.updateSession(header)
		if c.conn.session != "abc" || c.conn.sessionTimeout != 0 {
			t.Errorf("%q: got %q, %v", header, c.conn.session, c.conn.sessionTimeout)
		}
		c.updateSession("abc;timeout=12")
		c.updateSession(header)
		c.updateSession("other;timeout=2")
		if c.conn.session != "abc" || c.conn.sessionTimeout != 12*time.Second {
			t.Errorf("%q changed negotiated session to %q, %v", header, c.conn.session, c.conn.sessionTimeout)
		}
	}
}

func TestSessionSetupAcceptance(t *testing.T) {
	const accepted = "RTSP/1.0 200 OK\r\nCSeq: 1\r\nSession: live;timeout=12\r\n\r\n"
	for _, tc := range []struct {
		name, responses string
		wantErr         bool
		id              string
		timeout         time.Duration
	}{
		{"stale and provisional", "RTSP/1.0 200 OK\r\nCSeq: 99\r\nSession: stale;timeout=2\r\n\r\nRTSP/1.0 100 Continue\r\nCSeq: 1\r\n\r\n" + accepted, false, "live", 12 * time.Second},
		{"missing CSeq", "RTSP/1.0 200 OK\r\nSession: live;timeout=12\r\n\r\n", false, "live", 12 * time.Second},
		{"invalid CSeq", "RTSP/1.0 200 OK\r\nCSeq: x\r\nSession: stale;timeout=2\r\n\r\n", true, "", 0},
		{"duplicate CSeq", "RTSP/1.0 200 OK\r\nCSeq: 1\r\nCSeq: 99\r\nSession: stale;timeout=2\r\n\r\n", true, "", 0},
		{"bad transport", "RTSP/1.0 200 OK\r\nCSeq: 1\r\nSession: stale;timeout=2\r\nTransport: RTP/AVP/TCP;interleaved=2-2\r\n\r\n", true, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, in, _ := channelClient()
			in.WriteString(tc.responses)
			err := c.Setup([]int{0})
			if (err != nil) != tc.wantErr || c.conn.session != tc.id || c.conn.sessionTimeout != tc.timeout {
				t.Fatalf("SETUP returned %v, session %q, timeout %v", err, c.conn.session, c.conn.sessionTimeout)
			}
		})
	}
}

func TestSessionRejectedSecondTransport(t *testing.T) {
	c, in, _ := channelClient()
	in.WriteString("RTSP/1.0 200 OK\r\nCSeq: 1\r\nSession: live;timeout=12\r\nTransport: RTP/AVP/TCP;interleaved=0-1\r\n\r\n" +
		"RTSP/1.0 200 OK\r\nCSeq: 2\r\nSession: live;timeout=2\r\nTransport: RTP/AVP/TCP;interleaved=0-1\r\n\r\n")
	if err := c.Setup([]int{0, 1}); err == nil || c.conn.session != "live" || c.conn.sessionTimeout != 12*time.Second {
		t.Fatalf("SETUP returned %v, session %q, timeout %v", err, c.conn.session, c.conn.sessionTimeout)
	}
}
