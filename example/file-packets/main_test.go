package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	file := testmedia.WriteFile(t, t.TempDir(), "clip.ts")
	var out bytes.Buffer
	if err := run(&out, file, 5, 0, 4); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 { // header and 5 packets
		t.Fatalf("got %d lines:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], "0:H264 K") || !strings.Contains(lines[2], "0.040") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}
