package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func probe(t *testing.T, file string) string {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,nb_read_frames", "-of", "csv=p=0", file).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, out)
	}
	return string(out)
}

func TestFile(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mkv")
	out := filepath.Join(dir, "out.mp4")
	if err := run(in, out, ""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if n := strings.Count(string(b), "moof"); n != 5 {
		t.Fatalf("%d fragments", n)
	}
	if got := probe(t, out); !strings.Contains(got, "h264,49") {
		t.Fatalf("ffprobe: %s", got)
	}
}

func TestSplitH265(t *testing.T) {
	dir := t.TempDir()
	cd, pkts := testmedia.VideoH265(t)
	in := testmedia.Write(t, filepath.Join(dir, "in.mkv"), []av.CodecData{cd}, pkts)
	seg := filepath.Join(dir, "seg")
	if err := run(in, "", seg); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(seg, "*"))
	if len(files) < 2 {
		t.Fatalf("files %v", files)
	}
	// init.mp4 + 1.m4s is a playable file.
	init, _ := os.ReadFile(filepath.Join(seg, "init.mp4"))
	first, _ := os.ReadFile(filepath.Join(seg, "1.m4s"))
	joined := filepath.Join(dir, "joined.mp4")
	os.WriteFile(joined, append(init, first...), 0o644)
	if got := probe(t, joined); !strings.Contains(got, "hevc") {
		t.Fatalf("ffprobe: %s", got)
	}
}
