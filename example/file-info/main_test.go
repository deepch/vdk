package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"clip.mp4", "clip.ts", "clip.flv", "clip.mkv"} {
		var out bytes.Buffer
		if err := run(&out, testmedia.WriteFile(t, dir, name), 0); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"track 0: H264 160x96", "track 1: AAC 48000 Hz", "track 0: 50 packets, 2s, 25.0/s", "5 key frames (GOP 10)"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in\n%s", name, want, out.String())
			}
		}
	}
}
