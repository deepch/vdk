package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	name := filepath.Join(t.TempDir(), "clip.h264")
	os.WriteFile(name, testmedia.RawH264(), 0o644)
	sps, pps, err := fromFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(&out, sps, pps); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Constrained Baseline (66)", "level:       1.1", "resolution:  160x96", "frame rate:  25", "codec tag:   avc1.42C00B"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}

	// The sprop line round-trips.
	line := strings.Fields(strings.Split(out.String(), "sprop:")[1])[0]
	sps2, pps2, err := fromSprop(line)
	if err != nil || !bytes.Equal(sps, sps2) || !bytes.Equal(pps, pps2) {
		t.Fatalf("sprop %q: %v", line, err)
	}
}
