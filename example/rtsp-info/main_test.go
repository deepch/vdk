package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, testmedia.RTSPServer(t, testmedia.RTSPOptions{}), 100, false, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track 0: H264 160x96", "track 1: AAC 48000 Hz, 1 ch", "key frames (GOP ~"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
