package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, testmedia.RTSPServer(t, testmedia.RTSPOptions{}), false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"media 0: video H264, payload type 96, clock 90000 Hz", "control: track0", "sprop: Z0LAC9kCjbARAAADAAEAAAMAMg8UKkg=", "media 1: audio AAC", "config: 1188"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
