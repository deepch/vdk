package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestRecord(t *testing.T) {
	dir := t.TempDir()
	addr := testmedia.FreeAddr(t)
	go newServer(context.Background(), addr, dir, "mkv", 10*time.Second, new(sync.WaitGroup)).ListenAndServe()
	testmedia.WaitTCP(t, addr)

	codecs, pkts := testmedia.Clip(t)
	pub, err := rtmp.Dial("rtmp://" + addr + "/live/cam1")
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	for _, p := range pkts {
		if err := pub.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	pub.WriteTrailer()
	pub.Close()

	var files []string
	for i := 0; i < 100 && len(files) == 0; i++ {
		time.Sleep(50 * time.Millisecond)
		files, _ = filepath.Glob(filepath.Join(dir, "live_cam1_*.mkv"))
	}
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	time.Sleep(200 * time.Millisecond) // the trailer
	codecs, got := testmedia.ReadFile(t, files[0])
	if video, audio, _ := testmedia.Count(codecs, got); video < 45 || audio < 80 {
		t.Fatalf("%d video, %d audio packets", video, audio)
	}
}
