package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go run(ctx, testmedia.DVRIPDevice(t), ln)

	mimes := testmedia.WebRTCPlay(t, func(offer string) (string, error) {
		res, err := http.Post("http://"+ln.Addr().String()+"/offer", "application/sdp", strings.NewReader(offer))
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}, 2, 10*time.Second)
	slices.Sort(mimes)
	if !slices.Equal(mimes, []string{"audio/PCMA", "video/H264"}) {
		t.Fatalf("media on %v", mimes)
	}
}
