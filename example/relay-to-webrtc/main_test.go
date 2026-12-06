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
)

func TestWHEP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := relay.NewHub(ctx, relay.Options{Logf: func(string, ...any) {}})
	hub.Add("cam", relay.Config{URL: testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), OnDemand: true})
	web := httptest.NewServer(handler(ctx, hub))
	defer web.Close()

	res, err := http.Post(web.URL+"/whep/nope", "application/sdp", strings.NewReader("v=0"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown camera: %d", res.StatusCode)
	}

	mimes := testmedia.WebRTCPlay(t, func(offer string) (string, error) {
		res, err := http.Post(web.URL+"/whep/cam", "application/sdp", strings.NewReader(offer))
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			t.Errorf("status %d", res.StatusCode)
		}
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}, 1, 10*time.Second)
	if len(mimes) != 1 || mimes[0] != "video/H264" {
		t.Fatalf("media on %v", mimes)
	}
	st, _ := hub.Get("cam")
	if !st.Running() {
		t.Fatal("on-demand camera is not running while watched")
	}
}
