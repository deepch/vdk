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
	"github.com/deepch/vdk/format/hls"
)

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestRun(t *testing.T) {
	for _, part := range []time.Duration{0, 200 * time.Millisecond} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		url := testmedia.RTSPServer(t, testmedia.RTSPOptions{Loop: true})
		go func() {
			done <- run(ctx, url, ln, hls.Options{SegmentDuration: 400 * time.Millisecond, PartDuration: part})
		}()
		base := "http://" + ln.Addr().String() + "/hls/"
		var playlist string
		for i := 0; i < 100; i++ {
			code, body := get(t, base+"index.m3u8")
			if code == 200 && strings.Count(body, "#EXTINF") >= 2 {
				playlist = body
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if playlist == "" {
			t.Fatal("no playlist with two segments")
		}
		if part > 0 && !strings.Contains(playlist, "#EXT-X-PART:") {
			t.Errorf("LL-HLS playlist without parts:\n%s", playlist)
		}
		if code, body := get(t, base+"init.mp4"); code != 200 || !strings.Contains(body, "ftyp") {
			t.Errorf("init.mp4: %d", code)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
