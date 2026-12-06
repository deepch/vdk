package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestContainer(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, testmedia.WriteFile(t, t.TempDir(), "clip.mkv"), 3); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "frame 0 0.000s key: IDR/I(") || !strings.Contains(out.String(), "frame 1 0.040s: slice/P(") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}

func TestAnnexB(t *testing.T) {
	dir := t.TempDir()
	h264 := filepath.Join(dir, "clip.h264")
	os.WriteFile(h264, testmedia.RawH264(), 0o644)
	h265 := filepath.Join(dir, "clip.h265")
	os.WriteFile(h265, testmedia.RawH265(), 0o644)
	var out bytes.Buffer
	if err := run(&out, h264, 2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "frame 0: AUD(2) SPS(23) PPS(5) SEI(623) IDR/I(") {
		t.Errorf("h264:\n%s", out.String())
	}
	out.Reset()
	if err := run(&out, h265, 2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "frame 0: AUD(3) VPS(") {
		t.Errorf("h265:\n%s", out.String())
	}
}
