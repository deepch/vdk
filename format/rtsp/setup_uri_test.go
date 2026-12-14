package rtsp

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
)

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
	} {
		t.Run(tc.name, func(t *testing.T) {
			const uri = "rtsp://cam/live"
			body := "v=0\r\nm=audio 0 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=control:" + tc.control + "\r\n"
			responses := fmt.Sprintf("RTSP/1.0 200 OK\r\n%sContent-Length: %d\r\n\r\n%sRTSP/1.0 200 OK\r\nCSeq: 2\r\n\r\n", tc.headers, len(body), body)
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
