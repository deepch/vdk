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
	// Publish in the background, 5 ms per packet, so the stream is still
	// going when the player joins.
	go func() {
		for _, p := range pkts {
			if pub.WritePacket(p) != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		pub.Close()
	}()
	time.Sleep(100 * time.Millisecond)

	// The server may not have registered the stream yet: retry.
	var play *rtmp.Conn
	var got []av.CodecData
	for i := 0; ; i++ {
		if play, err = rtmp.Dial(url); err != nil {
			t.Fatal(err)
		}
		play.NetConn().SetDeadline(time.Now().Add(5 * time.Second))
		if got, err = play.Streams(); err == nil {
			break
		}
		play.Close()
		if i == 50 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer play.Close()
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
