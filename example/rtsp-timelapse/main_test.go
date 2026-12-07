package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	for _, name := range []string{"t.mkv", "t.mp4"} {
		out := filepath.Join(t.TempDir(), name)
		cfg := config{out: out, every: 800 * time.Millisecond, fps: 10, frames: 6}
		n, err := run(context.Background(), testmedia.RTSPServer(t, testmedia.RTSPOptions{Loop: true}), cfg)
		if err != nil || n != 6 {
			t.Fatalf("%d frames: %v", n, err)
		}
		codecs, pkts := testmedia.ReadFile(t, out)
		video, _, keys := testmedia.Count(codecs, pkts)
		if video != 6 || keys != 6 || pkts[5].Time != 500*time.Millisecond {
			t.Fatalf("%s: %d frames, %d keys, last at %v", name, video, keys, pkts[5].Time)
		}
	}
}
