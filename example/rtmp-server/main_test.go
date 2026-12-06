package main

import (
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestPublishPlay(t *testing.T) {
	addr := testmedia.FreeAddr(t)
	go newServer(addr).ListenAndServe()
	testmedia.WaitTCP(t, addr)
	url := "rtmp://" + addr + "/live/test"

	codecs, pkts := testmedia.Clip(t)
	pub, err := rtmp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	// Publish half the clip so the server has a GOP, then start a player.
	for _, p := range pkts[:len(pkts)/2] {
		if err := pub.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)

	play, err := rtmp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer play.Close()
	go func() {
		for _, p := range pkts[len(pkts)/2:] {
			pub.WritePacket(p)
		}
		pub.Close()
	}()
	got, err := play.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Type() != av.H264 || got[1].Type() != av.AAC {
		t.Fatalf("codecs %v", got)
	}
	first, err := play.ReadPacket()
	if err != nil {
		t.Fatal(err)
	}
	if !first.IsKeyFrame || first.Idx != 0 {
		t.Fatalf("player starts with key=%v idx=%d", first.IsKeyFrame, first.Idx)
	}
}
