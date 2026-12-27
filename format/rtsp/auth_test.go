package rtsp

import (
	"bufio"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func authClient(replies ...string) (*Client, *setupRecorder) {
	rec := new(setupRecorder)
	u, _ := url.Parse("rtsp://user:pass@cam/live")
	return &Client{url: u, requestUri: "rtsp://cam/live", conn: &connWithTimeout{Conn: rec}, brconn: bufio.NewReader(strings.NewReader(strings.Join(replies, "")))}, rec
}

func challengeReply(seq int, challenge string) string {
	return handshakeReply(401, fmt.Sprint(seq), "WWW-Authenticate: "+challenge+"\r\n", "")
}

func TestDigestTracksAndPlay(t *testing.T) {
	sdp := handshakeSDP + "a=control:a%2Fb?x=1\r\n" + strings.TrimPrefix(handshakeSDP, "v=0\r\n") + "a=control:second\r\n"
	const challenge = `Digest realm="cam", nonce="a,b==", qop="auth-int, auth", opaque="x=y"`
	const fresh = `Digest realm="cam", nonce="new", qop=auth`
	rejected := string(block(0, 8, true, 1, 0, []byte("x")))
	accepted := string(block(0, 8, true, 2, 160, []byte("y")))
	c, rec := authClient(
		handshakeReply(200, "1", "", sdp),
		challengeReply(2, challenge),
		handshakeReply(200, "3", "Session: ok\r\n", ""),
		handshakeReply(200, "4", "", ""),
		rejected+challengeReply(5, fresh),
		accepted+handshakeReply(200, "6", "", ""),
	)
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.Setup([]int{0, 1}); err != nil {
		t.Fatal(err)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	if len(c.earlyBlocks) != 1 || string(c.earlyBlocks[0]) != accepted {
		t.Fatalf("early blocks %q", c.earlyBlocks)
	}
	requests := strings.Split(strings.TrimSuffix(rec.requests.String(), "\r\n\r\n"), "\r\n\r\n")
	if len(requests) != 6 {
		t.Fatal(requests)
	}
	cnonce := regexp.MustCompile(`cnonce="([^"]+)"`)
	for i, target := range []string{
		"SETUP rtsp://cam/live/a%2Fb?x=1",
		"SETUP rtsp://cam/live/second",
		"PLAY rtsp://cam/live",
		"PLAY rtsp://cam/live",
	} {
		req := requests[i+2]
		nonce, nc := "a,b==", fmt.Sprintf("%08x", i+1)
		if i == 3 {
			nonce, nc = "new", "00000001"
		} else if !strings.Contains(req, `opaque="x=y"`) {
			t.Fatal(req)
		}
		m := cnonce.FindStringSubmatch(req)
		if len(m) != 2 {
			t.Fatal(req)
		}
		method, uri, _ := strings.Cut(target, " ")
		digest := md5hash(md5hash("user:cam:pass") + ":" + nonce + ":" + nc + ":" + m[1] + ":auth:" + md5hash(method+":"+uri))
		for _, part := range []string{target + " RTSP/1.0", fmt.Sprintf("CSeq: %d", i+3), `nonce="` + nonce + `"`, `uri="` + uri + `"`, "qop=auth", "nc=" + nc, `response="` + digest + `"`} {
			if !strings.Contains(req, part) {
				t.Errorf("missing %s in %s", part, req)
			}
		}
	}
}

func TestAuthRejectUnsupported(t *testing.T) {
	for _, h := range []string{
		`Digest realm="cam"`,
		`Unknown realm="cam"`,
		`Digest realm="cam", nonce="x", qop="auth-int"`,
		`Digest realm="cam", nonce="x", algorithm=SHA-256`,
		`Digest realm="cam", nonce="broken`,
	} {
		c, rec := authClient(challengeReply(1, h), handshakeReply(200, "2", "", handshakeSDP))
		if _, err := c.Describe(); err == nil || c.conn.cseq != 1 {
			t.Errorf("%s: %s", h, rec.requests.String())
		}
	}
}

func TestDigestLegacyOptions(t *testing.T) {
	c, rec := authClient(challengeReply(1, `dIgEsT Realm = "a,\"b", NONCE="n,=="`), handshakeReply(200, "2", "", handshakeSDP))
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	want := md5hash(md5hash(`user:a,"b:pass`) + ":n,==:" + md5hash("DESCRIBE:rtsp://cam/live"))
	wire := rec.requests.String()
	if c.conn.cseq != 2 || !strings.Contains(wire, `realm="a,\"b"`) || !strings.Contains(wire, `response="`+want+`"`) || strings.Contains(wire, "qop=") {
		t.Fatal(wire)
	}
}

func TestAuthForeignTrack(t *testing.T) {
	const basic = `Basic realm="cam"`
	for _, uri := range []string{"rtsp://hidden@other/live", "rtsps://cam/live", "rtsp://cam:555/live"} {
		c, rec := authClient(challengeReply(1, basic), handshakeReply(200, "2", "Session: old\r\n", handshakeSDP+"a=control:"+uri+"\r\n"), challengeReply(3, basic))
		c.Headers = []string{"X-Camera: private"}
		if _, err := c.Describe(); err != nil {
			t.Fatal(err)
		}
		rec.requests.Reset()
		if err := c.Setup([]int{0}); err == nil || c.conn.cseq != 3 {
			t.Fatal(err, c.conn.cseq)
		}
		for _, key := range []string{"Authorization:", "Session:", "X-Camera:", "hidden@"} {
			if strings.Contains(rec.requests.String(), key) {
				t.Fatal(rec.requests.String())
			}
		}
	}
}

func TestAuthRetryBudget(t *testing.T) {
	const digest = `Digest realm="cam", nonce="test", qop=auth`
	c, rec := authClient(challengeReply(1, digest), challengeReply(2, digest))
	if err := c.Play(); err == nil || c.conn.cseq != 2 {
		t.Fatal(err, rec.requests.String())
	}
	for _, first := range []bool{true, false} {
		replies := []string{handshakeReply(200, "1", "", handshakeSDP+"a=control:t\r\n")}
		if first {
			replies = append(replies, challengeReply(2, digest), handshakeReply(461, "3", "", ""))
		} else {
			replies = append(replies, handshakeReply(461, "2", "", ""), challengeReply(3, digest))
		}
		c, rec := authClient(append(replies, challengeReply(4, digest))...)
		if _, err := c.Describe(); err != nil {
			t.Fatal(err)
		}
		err := c.Setup([]int{0})
		if c.udp != nil {
			c.udp.close()
		}
		if err == nil || !strings.Contains(err.Error(), "401") || c.conn.cseq != 4 {
			t.Fatal(err, rec.requests.String())
		}
		requests := strings.Split(rec.requests.String(), "\r\n\r\n")
		i := 1
		if !first {
			i = 2
		}
		_, a, _ := strings.Cut(requests[i], "Transport: ")
		_, b, _ := strings.Cut(requests[i+1], "Transport: ")
		if a == "" || a != b {
			t.Fatal(requests)
		}
	}
}

func TestDigestKeepaliveClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, r := keepalivePipe(t, false, 100*time.Millisecond)
		c.url, _ = url.Parse("rtsp://user:pass@camera/live")
		playPipe(t, c, b, r)
		clone, err := c.HandleCodecDataChange()
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- clone.Play() }()
		expectMethod(t, r, "PLAY", 2)
		if _, err := fmt.Fprint(b, challengeReply(2, `Digest realm="cam", nonce="fresh", qop=auth`)); err != nil {
			t.Fatal(err)
		}
		for i, method := range []string{"PLAY", "OPTIONS", "TEARDOWN"} {
			if method == "TEARDOWN" {
				go func() { done <- c.Close() }()
			}
			line, err := r.ReadLine()
			if err != nil || line != method+" rtsp://camera/live RTSP/1.0" {
				t.Fatal(line, err)
			}
			h, err := r.ReadMIMEHeader()
			if err != nil || h.Get("CSeq") != fmt.Sprint(i+3) || !strings.Contains(h.Get("Authorization"), fmt.Sprintf("nc=%08x", i+1)) {
				t.Fatal(h, err)
			}
			if method == "PLAY" {
				if _, err := fmt.Fprint(b, handshakeReply(200, "3", "", "")); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestDigestRepeatedNonce(t *testing.T) {
	const challenge = `Digest realm="cam", nonce="same", qop=auth`
	c, rec := authClient(challengeReply(1, challenge), challengeReply(2, challenge), handshakeReply(200, "3", "", handshakeSDP))
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	wire := rec.requests.String()
	m := regexp.MustCompile(`cnonce="([^"]+)"`).FindAllStringSubmatch(wire, -1)
	if len(m) != 2 || m[0][1] != m[1][1] || !strings.Contains(wire, "nc=00000002") {
		t.Fatal(wire)
	}
}

func TestSetupRetryCSeq(t *testing.T) {
	const challenge = "WWW-Authenticate: Digest realm=\"cam\", nonce=\"test\"\r\n"
	const success = "RTSP/1.0 200 OK\r\nSession: ok\r\n\r\n"
	for _, order := range [][2]int{{401, 461}, {461, 401}} {
		first, second := order[0], order[1]
		for _, tc := range []struct {
			name, seq string
			wantSeq   uint
			wantErr   bool
		}{
			{"matched", "CSeq: 3\r\n", 4, false},
			{"missing", "", 3, true},
			{"stale", "CSeq: 2\r\n", 3, false},
			{"duplicate", "CSeq: 3\r\nCSeq: 3\r\n", 3, true},
		} {
			t.Run(fmt.Sprintf("%d-%d/%s", first, second, tc.name), func(t *testing.T) {
				c, rec := authClient(
					handshakeReply(200, "1", "", handshakeSDP+"a=control:t\r\n"),
					handshakeReply(first, "2", challenge, ""),
					fmt.Sprintf("RTSP/1.0 %d Test\r\n%s%s\r\n", second, tc.seq, challenge),
					success,
				)
				defer func() {
					if c.udp != nil {
						c.udp.close()
					}
				}()
				if _, err := c.Describe(); err != nil {
					t.Fatal(err)
				}
				err := c.Setup([]int{0})
				wantUDP := first == 461 || tc.wantSeq == 4
				if (err != nil) != tc.wantErr || c.conn.cseq != tc.wantSeq || (c.udp != nil) != wantUDP {
					t.Fatalf("err=%v session=%q UDP=%t requests=%s", err, c.sessionID(), c.udp != nil, rec.requests.String())
				}
				if err == nil && c.sessionID() != "ok" {
					t.Fatal("SETUP without CSeq did not establish the session")
				}
			})
		}
	}
}
