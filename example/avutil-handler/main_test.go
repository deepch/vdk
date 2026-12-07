package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestHandlers(t *testing.T) {
	register()
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mp4")
	out := filepath.Join(dir, "out.h264")
	if err := run(in, out); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if !bytes.HasPrefix(b, []byte{0, 0, 0, 1, 0x67}) { // starts with the SPS
		t.Fatalf("starts with % x", b[:8])
	}
	if err := run(in, "null:"); err != nil {
		t.Fatal(err)
	}
}
