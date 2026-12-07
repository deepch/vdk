package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	for _, format := range []string{"mkv", "mp4", "ts"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			cfg := config{dir: dir, format: format, segment: time.Second, keep: 3}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Loop: true}), cfg) }()
			var files []string
			for i := 0; i < 200 && len(files) < 4; i++ {
				time.Sleep(20 * time.Millisecond)
				files, _ = filepath.Glob(filepath.Join(dir, "*."+format))
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			files, _ = filepath.Glob(filepath.Join(dir, "*."+format))
			if len(files) != 3 {
				t.Fatalf("files %v, want the newest 3", files)
			}
			for _, f := range files[:2] { // the last one may be short
				codecs, pkts := testmedia.ReadFile(t, f)
				video, _, keys := testmedia.Count(codecs, pkts)
				first := -1
				for i, p := range pkts {
					if codecs[p.Idx].Type().IsVideo() {
						first = i
						break
					}
				}
				if video != 30 || keys != 3 || first < 0 || !pkts[first].IsKeyFrame {
					t.Errorf("%s: %d frames, %d key frames, first video packet %d", f, video, keys, first)
				}
			}
		})
	}
}
