package main

import (
	"context"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestRun(t *testing.T) {
	addr := testmedia.FreeAddr(t)
	got := make(chan []av.Packet, 1)
	codecsc := make(chan []av.CodecData, 1)
	srv := &rtmp.Server{Addr: addr, HandlePublish: func(c *rtmp.Conn) {
		defer c.Close()
		codecs, err := c.Streams()
		if err != nil {
			t.Error(err)
		}
		codecsc <- codecs
		var pkts []av.Packet
		for len(pkts) < 60 {
			p, err := c.ReadPacket()
			if err != nil {
				break
			}
			pkts = append(pkts, p)
		}
		got <- pkts
	}}
	go srv.ListenAndServe()
	testmedia.WaitTCP(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), "rtmp://"+addr+"/live/cam")
	}()
	codecs := <-codecsc
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
		t.Fatalf("codecs %v", codecs)
	}
	select {
	case pkts := <-got:
		if len(pkts) < 60 || !pkts[0].IsKeyFrame || pkts[0].Time != 0 {
			t.Fatalf("%d packets, first key %v at %v", len(pkts), pkts[0].IsKeyFrame, pkts[0].Time)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout")
	}
	cancel()
	<-done // the server hung up; any error is fine here
}
