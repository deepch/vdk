package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/hls"
	"github.com/deepch/vdk/format/rtmp"
)

func TestPublish(t *testing.T) {
	s := newServer(hls.Options{SegmentDuration: 400 * time.Millisecond})
	addr := testmedia.FreeAddr(t)
	go (&rtmp.Server{Addr: addr, HandlePublish: s.publish}).ListenAndServe()
	testmedia.WaitTCP(t, addr)
	web := httptest.NewServer(s)
	defer web.Close()

	codecs, pkts := testmedia.Clip(t)
	pub, err := rtmp.Dial("rtmp://" + addr + "/live/test")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	for _, p := range pkts {
		if err := pub.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}

	get := func(path string) (int, string) {
		res, err := http.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	var playlist string
	for i := 0; i < 100; i++ {
		if code, body := get("/hls/live/test/index.m3u8"); code == 200 && strings.Contains(body, "seg/") {
			playlist = body
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if playlist == "" {
		t.Fatal("no playlist")
	}
	var seg string
	for _, line := range strings.Split(playlist, "\n") {
		if strings.HasPrefix(line, "seg/") {
			seg = line
			break
		}
	}
	if code, body := get("/hls/live/test/" + seg); code != 200 || !strings.Contains(body, "moof") {
		t.Fatalf("%s: %d", seg, code)
	}
	if code, _ := get("/hls/live/other/index.m3u8"); code != 404 {
		t.Fatalf("unknown stream: %d", code)
	}
}
