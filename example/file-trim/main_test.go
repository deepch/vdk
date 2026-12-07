package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestTrim(t *testing.T) {
	dir := t.TempDir()
	for _, in := range []string{"in.mp4", "in.mkv", "in.ts"} {
		src := testmedia.WriteFile(t, dir, in)
		out := filepath.Join(dir, "out-"+in+".mkv")
		// Key frames are every 0.4 s: -ss 0.5s starts at 0.4 s, and the
		// clip lasts until 0.5+0.8 = 1.3 s.
		if err := run(src, out, 500*time.Millisecond, 800*time.Millisecond); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		codecs, pkts := testmedia.ReadFile(t, out)
		video, _, keys := testmedia.Count(codecs, pkts)
		if !pkts[0].IsKeyFrame || pkts[0].Time != 0 || video != 23 || keys != 3 {
			t.Errorf("%s: first key %v at %v, %d frames, %d keys", in, pkts[0].IsKeyFrame, pkts[0].Time, video, keys)
		}
	}
}
