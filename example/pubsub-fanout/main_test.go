package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mkv")
	out := filepath.Join(dir, "out.mkv")
	res, err := run(context.Background(), in, out, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	// The recorder gets everything, the slow consumer much less.
	if res.source < 140 || res.recorded != res.source || res.slow >= res.source/2 {
		t.Fatalf("%+v", res)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	if video, _, _ := testmedia.Count(codecs, pkts); video != 50 {
		t.Fatalf("recorded %d frames", video)
	}
}
