package main

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/flv"
)

func TestRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), ln)
	}()

	res, err := http.Get("http://" + ln.Addr().String() + "/live.flv")
	if err != nil {
		t.Fatal(err)
	}
	if ct := res.Header.Get("Content-Type"); ct != "video/x-flv" {
		t.Fatalf("content type %q", ct)
	}
	d := flv.NewDemuxer(res.Body)
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
		t.Fatalf("codecs %v", codecs)
	}
	keys := 0
	for keys < 2 {
		pkt, err := d.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if pkt.IsKeyFrame {
			keys++
		}
	}
	res.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
