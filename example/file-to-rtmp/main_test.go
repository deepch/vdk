package main

import (
	"context"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestLoop(t *testing.T) {
	file := testmedia.WriteFile(t, t.TempDir(), "clip.flv")
	addr := testmedia.FreeAddr(t)
	got := make(chan []av.Packet, 1)
	go (&rtmp.Server{Addr: addr, HandlePublish: func(c *rtmp.Conn) {
		defer c.Close()
		c.Streams()
		var pkts []av.Packet
		for {
			p, err := c.ReadPacket()
			if err != nil {
				break
			}
			pkts = append(pkts, p)
		}
		got <- pkts
	}}).ListenAndServe()
	testmedia.WaitTCP(t, addr)

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := run(ctx, file, "rtmp://"+addr+"/live/test", true); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 2*time.Second {
		t.Fatal("not paced in real time")
	}
	pkts := <-got
	// 2.5 s of a looped 2 s clip: the second pass continues the timeline.
	var last time.Duration
	video := 0
	for _, p := range pkts {
		if p.Idx == 0 {
			video++
			if p.Time < last {
				t.Fatalf("time went back to %v", p.Time)
			}
			last = p.Time
		}
	}
	if video < 55 || last < 2*time.Second {
		t.Fatalf("%d frames up to %v", video, last)
	}
}
