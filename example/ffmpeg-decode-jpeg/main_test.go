//go:build ffmpeg

package main

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
)

// The clip has a key frame every 400 ms: every 800 ms gives the key
// frames at 0, 800 ms and 1.6 s.
func TestDecodeJPEG(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mp4")
	pattern := filepath.Join(dir, "thumb-%d.jpg")
	if err := run(in, pattern, 800*time.Millisecond, 5, 90); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		f, err := os.Open(fmt.Sprintf(pattern, i))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != image.Rect(0, 0, 160, 96) {
			t.Fatalf("picture %d: %v", i, img.Bounds())
		}
	}
	if _, err := os.Stat(fmt.Sprintf(pattern, 4)); err == nil {
		t.Fatal("a fourth picture")
	}
}

func TestNoVideo(t *testing.T) {
	dir := t.TempDir()
	acd, audio := testmedia.Audio(t)
	for i := range audio {
		audio[i].Idx = 0
	}
	in := testmedia.Write(t, filepath.Join(dir, "audio.mkv"), []av.CodecData{acd}, audio)
	if err := run(in, filepath.Join(dir, "x-%d.jpg"), time.Second, 1, 90); err == nil {
		t.Fatal("no error without video")
	}
}
