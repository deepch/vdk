package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRemux(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mkv")
	for _, ext := range []string{".mp4", ".ts", ".flv", ".mkv"} {
		out := filepath.Join(dir, "out"+ext)
		if _, err := run(context.Background(), in, out, false, false); err != nil {
			t.Fatalf("%s: %v", ext, err)
		}
		codecs, pkts := testmedia.ReadFile(t, out)
		video, audio, keys := testmedia.Count(codecs, pkts)
		if video != 50 || audio < 90 || keys != 5 {
			t.Errorf("%s: %d video, %d audio, %d keys", ext, video, audio, keys)
		}
	}
	// Audio only.
	out := filepath.Join(dir, "sound.aac")
	if _, err := run(context.Background(), in, out, true, false); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	if len(codecs) != 1 || codecs[0].Type() != av.AAC || len(pkts) < 90 {
		t.Fatalf("aac: %v, %d packets", codecs, len(pkts))
	}
}
