package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestSplit(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mp4")
	files, err := run(in, filepath.Join(dir, "part-%02d.ts"), 700*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	// Key frames every 0.4 s: pieces of 0.8 s, 0.8 s and the rest.
	if len(files) != 3 {
		t.Fatalf("files %v", files)
	}
	total := 0
	for _, f := range files {
		codecs, pkts := testmedia.ReadFile(t, f)
		video, _, _ := testmedia.Count(codecs, pkts)
		total += video
		if !pkts[0].IsKeyFrame && pkts[0].Idx == 0 {
			t.Errorf("%s does not start with a key frame", f)
		}
	}
	if total != 50 {
		t.Fatalf("%d frames in all pieces", total)
	}
}
