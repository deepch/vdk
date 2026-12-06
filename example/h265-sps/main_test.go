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
	name := filepath.Join(t.TempDir(), "clip.h265")
	os.WriteFile(name, testmedia.RawH265(), 0o644)
	vps, sps, pps, err := fromFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(&out, vps, sps, pps); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"profile:    Main (1)", "tier:       Main", "level:      1.0", "resolution: 160x96", "codec tag:  hvc1.", "hvcC:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	t.Log(out.String())
}
