package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestFanOut(t *testing.T) {
	codecs, pkts := testmedia.Clip(t)
	// The source plays the clip in real time and ends.
	srcAddr := testmedia.FreeAddr(t)
	go (&rtmp.Server{Addr: srcAddr, HandlePlay: func(c *rtmp.Conn) {
		defer c.Close()
		c.WriteHeader(codecs)
		start := time.Now()
		for _, p := range pkts {
			time.Sleep(time.Until(start.Add(p.Time)))
			if c.WritePacket(p) != nil {
				return
			}
		}
		c.WriteTrailer()
	}}).ListenAndServe()

	// Two destinations count what they receive.
	var mu sync.Mutex
	got := map[string]int{}
	var dests []string
	for _, name := range []string{"a", "b"} {
		addr := testmedia.FreeAddr(t)
		go (&rtmp.Server{Addr: addr, HandlePublish: func(c *rtmp.Conn) {
			defer c.Close()
			cs, err := c.Streams()
			if err != nil || cs[0].Type() != av.H264 {
				t.Errorf("%s: %v %v", name, cs, err)
			}
			for {
				if _, err := c.ReadPacket(); err != nil {
					return
				}
				mu.Lock()
				got[name]++
				mu.Unlock()
			}
		}}).ListenAndServe()
		testmedia.WaitTCP(t, addr)
		dests = append(dests, "rtmp://"+addr+"/live/"+name)
	}
	testmedia.WaitTCP(t, srcAddr)

	if err := run(context.Background(), "rtmp://"+srcAddr+"/live/in", dests, 100*time.Millisecond); err != nil {
		t.Logf("source ended: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if got["a"] < 50 || got["b"] < 50 {
		t.Fatalf("received %v", got)
	}
}
