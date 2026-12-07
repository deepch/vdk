package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/hls"
)

func TestOnDemand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := relay.NewHub(ctx, relay.Options{Logf: func(string, ...any) {}, IdleTimeout: 100 * time.Millisecond})
	hub.Add("cam", relay.Config{URL: testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), OnDemand: true})
	s := newServer(ctx, hub, 300*time.Millisecond, hls.Options{SegmentDuration: 400 * time.Millisecond})
	web := httptest.NewServer(s)
	defer web.Close()

	get := func(path string) (int, string) {
		res, err := http.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := get("/hls/nope/index.m3u8"); code != 404 {
		t.Fatalf("unknown camera: %d", code)
	}
	ok := false
	for i := 0; i < 100 && !ok; i++ {
		code, body := get("/hls/cam/index.m3u8")
		ok = code == 200 && strings.Count(body, "#EXTINF") >= 2
		time.Sleep(50 * time.Millisecond)
	}
	if !ok {
		t.Fatal("no playlist")
	}
	st, _ := hub.Get("cam")
	if !st.Running() {
		t.Fatal("camera not running while watched")
	}
	// No more requests: the packager stops, then the on-demand camera.
	for i := 0; i < 100 && st.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if st.Running() {
		t.Fatal("camera still running without viewers")
	}
}
