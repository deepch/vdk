package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mp4")
	out := filepath.Join(dir, "vod")
	n, err := run(in, out, 700*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("%d segments", n)
	}
	pl, _ := os.ReadFile(filepath.Join(out, "index.m3u8"))
	want := "#EXTINF:0.800,\nseg-000.ts\n#EXTINF:0.800,\nseg-001.ts\n#EXTINF:0.400,\nseg-002.ts\n#EXT-X-ENDLIST\n"
	if !strings.HasSuffix(string(pl), want) || !strings.Contains(string(pl), "#EXT-X-TARGETDURATION:1\n") {
		t.Fatalf("playlist:\n%s", pl)
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	got, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-select_streams", "v", "-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", filepath.Join(out, "index.m3u8")).CombinedOutput()
	if err != nil || strings.Fields(string(got))[0] != "50" {
		t.Fatalf("ffprobe: %v %s", err, got)
	}
}
