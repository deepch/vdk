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
)

func TestRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := config{dir: t.TempDir(), pre: time.Second, post: 400 * time.Millisecond}
	go run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), ln, cfg)
	time.Sleep(1500 * time.Millisecond) // fill the pre-roll

	res, err := http.Post("http://"+ln.Addr().String()+"/trigger?wait=1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	name := strings.TrimSpace(string(b))
	codecs, pkts := testmedia.ReadFile(t, name)
	video, _, keys := testmedia.Count(codecs, pkts)
	// About 1 s before (from a key frame) and 0.4 s after the trigger.
	if dur := pkts[len(pkts)-1].Time; dur < 900*time.Millisecond || dur > 2*time.Second || keys < 2 {
		t.Fatalf("%s: %d frames, %d key frames, %v", name, video, keys, dur)
	}
}
