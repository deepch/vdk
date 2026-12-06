package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestConfig(t *testing.T) {
	var out bytes.Buffer
	if err := fromConfig(&out, "1190"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AAC LC (2)", "48000 Hz", "channels:    2", "mp4a.40.2", "ADTS header: ff f1 4c 80 0d"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}

func TestADTS(t *testing.T) {
	name := filepath.Join(t.TempDir(), "a.aac")
	os.WriteFile(name, testmedia.RawAAC(), 0o644)
	var out bytes.Buffer
	if err := fromADTS(&out, name); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AAC LC", "48000 Hz", "frames:      95", "duration:    2.027s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
