package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func (*setupRecorder) SetReadDeadline(time.Time) error  { return nil }
func (*setupRecorder) SetWriteDeadline(time.Time) error { return nil }

type setupRecorder struct {
	net.Conn
	requests strings.Builder
}

func (r *setupRecorder) Write(p []byte) (int, error) { return r.requests.Write(p) }

func TestSetupControlURI(t *testing.T) {
	const base = "Content-Base: rtsp://media/base/\r\n"
	const location = "Content-Location: rtsp://other/path/video.sdp\r\n"
	for _, tc := range []struct{ name, headers, control, want string }{
		{"base wins", base + location, "a", "rtsp://media/base/a"},
		{"location", location, "a", "rtsp://other/path/a"},
		{"relative location", "Content-Location: clips/video.sdp\r\n", "a", "rtsp://cam/clips/a"},
		{"invalid base", "Content-Base: %zz\r\n" + location, "a", "rtsp://other/path/a"},
		{"absolute", base, "rtsp://remote/x", "rtsp://remote/x"},
		{"secure", base, "rtsps://remote/x", "rtsps://remote/x"},
		{"root", base, "/track?x=1", "rtsp://media/track?x=1"},
		{"secure base", "Content-Base: rtsps://user@media/base/\r\n", "a", "rtsps://media/base/a"},
		{"fallback", "", "a", "rtsp://cam/live/a"},
		{"query fallback", "", "?track=1", "rtsp://cam/live?track=1"},
		{"query with location", location, "?track=1", "rtsp://other/path/video.sdp?track=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const uri = "rtsp://cam/live"
			body := "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:" + tc.control + "\r\n"
			responses := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\n%sContent-Length: %d\r\n\r\n%sRTSP/1.0 200 OK\r\nCSeq: 2\r\n\r\n", tc.headers, len(body), body)
			rec := new(setupRecorder)
			c := Client{requestUri: uri, conn: &connWithTimeout{Conn: rec}, brconn: bufio.NewReader(strings.NewReader(responses))}
			if _, err := c.Describe(); err != nil {
				t.Fatal(err)
			}
			rec.requests.Reset()
			if err := c.Setup([]int{0}); err != nil {
				t.Fatal(err)
			}
			got, _, _ := strings.Cut(rec.requests.String(), "\r\n")
			if want := "SETUP " + tc.want + " RTSP/1.0"; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if c.requestUri != uri {
				t.Errorf("session URI changed to %q", c.requestUri)
			}
		})
	}
}

func (r *setupRecorder) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 554}
}

func TestSetupControlURIRetry461(t *testing.T) {
	const body = "v=0\r\na=control:all\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:a\r\n"
	responses := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Base: rtsp://media/base/\r\nContent-Length: %d\r\n\r\n%s", len(body), body) +
		"RTSP/1.0 461 Unsupported Transport\r\nCSeq: 2\r\n\r\n" +
		"RTSP/1.0 200 OK\r\nCSeq: 3\r\n\r\n"
	rec := new(setupRecorder)
	c := Client{requestUri: "rtsp://cam/live", conn: &connWithTimeout{Conn: rec}, brconn: bufio.NewReader(strings.NewReader(responses))}
	defer func() {
		if c.udp != nil {
			c.udp.close()
		}
	}()
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	rec.requests.Reset()
	if err := c.Setup([]int{0}); err != nil {
		t.Fatal(err)
	}
	requests := strings.Split(strings.TrimSuffix(rec.requests.String(), "\r\n\r\n"), "\r\n\r\n")
	if len(requests) != 2 {
		t.Fatalf("expected two SETUP requests, got %q", requests)
	}
	for i, transport := range []string{"RTP/AVP/TCP;unicast;interleaved=", "RTP/AVP;unicast;client_port="} {
		if !strings.HasPrefix(requests[i], "SETUP rtsp://media/base/a RTSP/1.0\r\n") || !strings.Contains(requests[i], "Transport: "+transport) {
			t.Errorf("unexpected request %d: %q", i+1, requests[i])
		}
	}
}
