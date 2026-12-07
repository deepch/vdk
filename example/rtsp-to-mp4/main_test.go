package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.mp4")
	if err := run(context.Background(), testmedia.RTSPServer(t, testmedia.RTSPOptions{}), out, time.Second); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	video, audio, keys := testmedia.Count(codecs, pkts)
	if len(codecs) != 2 || video != 25 || audio < 40 || keys != 3 {
		t.Fatalf("codecs %v video %d audio %d keys %d", codecs, video, audio, keys)
	}
}
