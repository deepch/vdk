package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.mkv")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := run(context.Background(), testmedia.RTSPServer(t, testmedia.RTSPOptions{}), f, time.Second, false); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	video, audio, _ := testmedia.Count(codecs, pkts)
	if len(codecs) != 2 || video != 25 || audio < 40 {
		t.Fatalf("codecs %v video %d audio %d", codecs, video, audio)
	}
}

// A live stream ends when the context is cancelled.
func TestLiveCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var buf bytes.Buffer // not seekable: live Matroska
	url := testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true, NoAudio: true})
	if err := run(ctx, url, &buf, 0, true); err != nil {
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Fatal("nothing written")
	}
}
