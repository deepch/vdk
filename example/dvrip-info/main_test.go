package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/dvrip"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, testmedia.DVRIPDevice(t), 60, dvrip.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track 0: H264 160x96", "track 1: PCM_ALAW 8000 Hz, 1 ch", "key frames (GOP ~10)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
