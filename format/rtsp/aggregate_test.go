package rtsp

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const controlOK = "200 OK\r\nSession: 42\r\n\r\n"

func controlDescription(headers, session, track string) string {
	body := "v=0\r\nu=rtsp://info/page\r\n"
	if session != "" {
		body += "a=control:" + session + "\r\n"
	}
	body += "m=audio 0 RTP/AVP 8\r\na=control:" + track + "\r\n"
	return fmt.Sprintf("200 OK\r\n%sContent-Length: %d\r\n\r\n%s", headers, len(body), body)
}

func checkControlRequests(t *testing.T, requests <-chan redirectRequest, want ...string) {
	t.Helper()
	for _, line := range want {
		req := <-requests
		if req.line != line+" RTSP/1.0" {
			t.Errorf("got %q, want %q", req.line, line)
		}
		if (strings.HasPrefix(line, "PLAY ") || strings.HasPrefix(line, "TEARDOWN ")) && req.header.Get("Session") != "42" {
			t.Errorf("missing session for %s", line)
		}
	}
}

func TestAggregateControl(t *testing.T) {
	const base = "Content-Base: rtsp://user@media/base/\r\n"
	const loc = "Content-Location: clips/file.sdp?x=1\r\n"
	for _, tc := range []struct{ name, headers, session, track, aggregate, setup string }{
		{"base wins", base + loc, "*", "a", "rtsp://media/base/", "rtsp://media/base/a"},
		{"location", loc, "?all=1", "*", "@/clips/file.sdp?all=1", "@/clips/file.sdp?x=1"},
		{"absolute", base, "rtsps://user@other/all", "rtsp://user@track/a", "rtsps://other/all", "rtsp://track/a"},
		{"relative", base, "all", "?a", "rtsp://media/base/all", "rtsp://media/base/?a"},
		{"fallback", "", "all", "a", "@/all", "@/live/a"},
		{"absent", base, "", "a", "@/live", "rtsp://media/base/a"},
		{"redirect", "", "*", "*", "@/new", "@/new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, requests := redirectServer(t, []string{controlDescription(tc.headers, tc.session, tc.track), controlOK, controlOK, controlOK, controlOK})
			source, path := target, "/live"
			if tc.name == "redirect" {
				source, _ = redirectServer(t, []string{moved(target + "/new")})
				path = "/new"
			}
			c := redirectDial(t, source)
			if _, err := c.Describe(); err != nil {
				t.Fatal(err)
			}
			if err := c.SetupAll(); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := c.Play(); err != nil {
					t.Fatal(err)
				}
			}
			clone, err := c.HandleCodecDataChange()
			if err != nil {
				t.Fatal(err)
			}
			if err := clone.Close(); err != nil {
				t.Fatal(err)
			}
			agg := strings.ReplaceAll(tc.aggregate, "@", target)
			checkControlRequests(t, requests, "DESCRIBE "+target+path, "SETUP "+strings.ReplaceAll(tc.setup, "@", target), "PLAY "+agg, "PLAY "+agg, "TEARDOWN "+agg)
		})
	}
}

func TestAggregateReconnect(t *testing.T) {
	script := func(host string) []string {
		return []string{"200 OK\r\n\r\n", controlDescription("Content-Base: rtsp://"+host+"/\r\n", "*", "a"), controlOK, controlOK}
	}
	second := script("two")
	second[3] += string(block(0, 8, true, 1, 0, []byte{9}))
	target, requests := redirectServer(t, script("one"), append(second, controlOK))
	uri := target + "/live"
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond, Timeout: 2 * time.Second, MaxRetries: 1})
	defer r.Close()
	if _, err := r.ReadPacket(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	for _, host := range []string{"one", "two"} {
		checkControlRequests(t, requests, "OPTIONS "+uri, "DESCRIBE "+uri, "SETUP rtsp://"+host+"/a", "PLAY rtsp://"+host+"/")
	}
	checkControlRequests(t, requests, "TEARDOWN rtsp://two/")
}

func TestInvalidControl(t *testing.T) {
	for _, control := range []string{"http://host/path", "rtsp:opaque", "rtsp:///missing", "%zz"} {
		for _, session := range []bool{false, true} {
			aggregate, track := "*", control
			if session {
				aggregate, track = control, "a"
			}
			target, _ := redirectServer(t, []string{controlDescription("", aggregate, track)})
			c := redirectDial(t, target)
			_, err := c.Describe()
			if !session && err == nil {
				err = c.SetupAll()
			}
			if err == nil || !strings.Contains(err.Error(), "invalid control URI") {
				t.Errorf("session=%t control=%q: %v", session, control, err)
			}
		}
	}
}

func TestAggregateDescribeAgain(t *testing.T) {
	target, requests := redirectServer(t, []string{controlDescription("", "/first", "a"), controlDescription("", "", "a"), controlOK, controlOK, controlOK})
	c := redirectDial(t, target)
	for i := 0; i < 2; i++ {
		if _, err := c.Describe(); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SetupAll(); err != nil {
		t.Fatal(err)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	c.Close()
	uri := target + "/live"
	checkControlRequests(t, requests, "DESCRIBE "+uri, "DESCRIBE "+uri, "SETUP "+uri+"/a", "PLAY "+uri, "TEARDOWN "+uri)
}

const aggregateChallenge = "401 Unauthorized\r\nWWW-Authenticate: Digest realm=\"cam\", nonce=\"test\", qop=auth\r\n\r\n"

func TestAggregateDigest(t *testing.T) {
	const track = "/track%2F1?fmt=8"
	const all = "/all%2Fstreams?mode=play"
	const foreign = "rtsp://other"
	for _, tc := range []struct{ name, media, session string }{
		{"same", "", ""},
		{"foreign track", foreign, ""},
		{"foreign aggregate", "", foreign},
		{"foreign both", foreign, foreign},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, requests := redirectServer(t, []string{aggregateChallenge, controlDescription("", tc.session+all, tc.media+track), controlOK, controlOK, controlOK})
			c := redirectDial(t, base)
			c.Headers = []string{"X-Camera-Key: private", "Cookie: camera"}
			if _, err := c.Describe(); err != nil {
				t.Fatal(err)
			}
			if err := c.SetupAll(); err != nil {
				t.Fatal(err)
			}
			if err := c.Play(); err != nil {
				t.Fatal(err)
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			<-requests // initial DESCRIBE before the challenge
			nc := 0
			for _, want := range []struct{ method, origin, path string }{
				{"DESCRIBE", "", "/live"},
				{"SETUP", tc.media, track},
				{"PLAY", tc.session, all},
				{"TEARDOWN", tc.session, all},
			} {
				req := <-requests
				uri := want.origin + want.path
				if want.origin == "" {
					uri = base + want.path
				}
				if req.line != want.method+" "+uri+" RTSP/1.0" {
					t.Fatalf("unexpected request %q", req.line)
				}
				if want.origin != "" {
					for _, key := range []string{"Authorization", "Cookie", "X-Camera-Key"} {
						if len(req.header.Values(key)) != 0 {
							t.Errorf("%s forwarded %s", req.line, key)
						}
					}
					continue
				}
				if req.header.Get("Cookie") != "camera" || req.header.Get("X-Camera-Key") != "private" {
					t.Errorf("%s lost custom headers", req.line)
				}
				nc++
				raw, ok := strings.CutPrefix(req.header.Get("Authorization"), "Digest ")
				params, valid := authParams(raw)
				if !ok || !valid || params["uri"] != uri || params["nonce"] != "test" || params["qop"] != "auth" || params["nc"] != fmt.Sprintf("%08x", nc) || params["cnonce"] == "" {
					t.Fatalf("invalid Digest fields for %s", req.line)
				}
				expected := md5hash(md5hash("alice:cam:secret") + ":test:" + params["nc"] + ":" + params["cnonce"] + ":auth:" + md5hash(want.method+":"+uri))
				if params["response"] != expected {
					t.Errorf("wrong Digest response for %s", req.line)
				}
			}
		})
	}
}

func TestAggregateForeignChallenge(t *testing.T) {
	base, requests := redirectServer(t, []string{aggregateChallenge, controlDescription("", "rtsp://other/all", "a"), controlOK, "401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"other\"\r\n\r\n", controlOK, controlOK})
	c := redirectDial(t, base)
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.SetupAll(); err != nil {
		t.Fatal(err)
	}
	if err := c.Play(); err == nil {
		t.Fatal("retried foreign PLAY")
	}
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	c.Close()
	for i := 0; i < 4; i++ {
		<-requests
	}
	req := <-requests
	if req.line != "OPTIONS "+base+"/live RTSP/1.0" || !strings.HasPrefix(req.header.Get("Authorization"), "Digest ") {
		t.Fatalf("foreign challenge changed authentication or triggered retry: %s", req.line)
	}
}

func TestDVRWildcardControl(t *testing.T) {
	for _, tc := range []struct {
		name, session, expected string
		override                bool
	}{
		{"default", "*", "/tracks/", false},
		{"DVR", "*", "/live?channel=7&subtype=0", true},
		{"explicit", "presentation", "/tracks/presentation", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, requests := redirectServer(t, []string{controlDescription("Content-Location: /tracks/\r\n", tc.session, "a"), controlOK, controlOK, controlOK})
			source := base + "/live?channel=7&subtype=0"
			c, err := DialTimeout(source, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.UseDescribeForWildcard = tc.override
			c.RtspTimeout = 2 * time.Second
			if _, err = c.Describe(); err != nil {
				t.Fatal(err)
			}
			if err = c.SetupAll(); err != nil {
				t.Fatal(err)
			}
			if err = c.Play(); err != nil {
				t.Fatal(err)
			}
			if err = c.Close(); err != nil {
				t.Fatal(err)
			}
			checkControlRequests(t, requests, "DESCRIBE "+source, "SETUP "+base+"/tracks/a", "PLAY "+base+tc.expected, "TEARDOWN "+base+tc.expected)
		})
	}
}
