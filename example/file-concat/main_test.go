package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestConcat(t *testing.T) {
	dir := t.TempDir()
	a := testmedia.WriteFile(t, dir, "a.mkv")
	b := testmedia.WriteFile(t, dir, "b.ts")
	out := filepath.Join(dir, "ab.mp4")
	if err := run(out, []string{a, b, a}); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	video, _, keys := testmedia.Count(codecs, pkts)
	if video != 150 || keys != 15 {
		t.Fatalf("%d frames, %d keys", video, keys)
	}
	var last time.Duration
	for _, p := range pkts {
		if p.Idx == 0 {
			if p.Time <= last && last > 0 {
				t.Fatalf("time went back to %v after %v", p.Time, last)
			}
			last = p.Time
		}
	}
	if last < 5900*time.Millisecond {
		t.Fatalf("ends at %v", last)
	}
	// Different codecs are rejected.
	h265, pk := testmedia.VideoH265(t)
	other := testmedia.Write(t, filepath.Join(dir, "c.mkv"), []av.CodecData{h265}, pk)
	if err := run(filepath.Join(dir, "x.mkv"), []string{a, other}); err == nil {
		t.Fatal("mixed codecs joined")
	}
}
