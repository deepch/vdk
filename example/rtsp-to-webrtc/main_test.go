package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/webrtcv4"
)

func TestRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), ln, webrtcv4.Options{})

	mimes := testmedia.WebRTCPlay(t, func(offer string) (string, error) {
		res, err := http.Post("http://"+ln.Addr().String()+"/offer", "application/sdp", strings.NewReader(offer))
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}, 1, 10*time.Second)
	// The camera sends H.264 and AAC; WebRTC gets the video only.
	if len(mimes) != 1 || mimes[0] != "video/H264" {
		t.Fatalf("got media on %v", mimes)
	}
}
