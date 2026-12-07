package main

import (
	"context"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	url := testmedia.RTSPServer(t, testmedia.RTSPOptions{})

	raw := filepath.Join(dir, "key.h264")
	if err := run(context.Background(), url, raw, 0); err != nil {
		t.Fatal(err)
	}
	testmedia.Exists(t, raw)

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	out := filepath.Join(dir, "snap.jpg")
	if err := run(context.Background(), url, out, 80); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 80 || b.Dy() != 48 {
		t.Fatalf("size %v", b)
	}
}
