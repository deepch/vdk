package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	h264 := filepath.Join(dir, "v.h264")
	h265 := filepath.Join(dir, "v.h265")
	aac := filepath.Join(dir, "a.aac")
	os.WriteFile(h264, testmedia.RawH264(), 0o644)
	os.WriteFile(h265, testmedia.RawH265(), 0o644)
	os.WriteFile(aac, testmedia.RawAAC(), 0o644)

	out := filepath.Join(dir, "out.mp4")
	if err := run(h264, aac, out, 25, false); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	video, audio, keys := testmedia.Count(codecs, pkts)
	if len(codecs) != 2 || video != 50 || keys != 5 || audio < 90 {
		t.Fatalf("mp4: %v, %d video, %d keys, %d audio", codecs, video, keys, audio)
	}

	out = filepath.Join(dir, "out.mkv")
	if err := run(h265, "", out, 50, true); err != nil {
		t.Fatal(err)
	}
	codecs, pkts = testmedia.ReadFile(t, out)
	if codecs[0].Type() != av.H265 || len(pkts) != 10 || pkts[1].Time != 20*time.Millisecond {
		t.Fatalf("mkv: %v, %d frames, second at %v", codecs, len(pkts), pkts[1].Time)
	}
}
