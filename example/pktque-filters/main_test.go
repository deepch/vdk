package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	// A recording that starts 5 s in, with audio before the first key frame.
	codecs, pkts := testmedia.Clip(t)
	for i := range pkts {
		pkts[i].Time += 5 * time.Second
	}
	pkts = pkts[3:] // starts with audio and P-frames before the key frame at 5.4 s
	file := testmedia.Write(t, filepath.Join(t.TempDir(), "in.mkv"), codecs, pkts)

	var out bytes.Buffer
	if err := run(&out, file, config{n: 4, wait: true, zero: true, dur: true}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.HasPrefix(lines[1], "0:H264   K        5.400") || !strings.Contains(lines[1], "     0.000") {
		t.Fatalf("output:\n%s", out.String())
	}

	out.Reset()
	if err := run(&out, file, config{n: 5, noAud: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "AAC") {
		t.Fatalf("audio not dropped:\n%s", out.String())
	}
}
