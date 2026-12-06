package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

func TestPlay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newServer(ctx)
	addr := testmedia.FreeAddr(t)
	go (&rtmp.Server{Addr: addr, HandlePublish: s.publish}).ListenAndServe()
	testmedia.WaitTCP(t, addr)
	web := httptest.NewServer(s.routes())
	defer web.Close()

	// Publish the clip in a loop, in real time.
	codecs, pkts := testmedia.Clip(t)
	pub, err := rtmp.Dial("rtmp://" + addr + "/live/test")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	go func() {
		start := time.Now()
		for loop := time.Duration(0); ctx.Err() == nil; loop += 2080 * time.Millisecond {
			for _, p := range pkts {
				p.Time += loop
				time.Sleep(time.Until(start.Add(p.Time)))
				if pub.WritePacket(p) != nil {
					return
				}
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)

	mimes := testmedia.WebRTCPlay(t, func(offer string) (string, error) {
		res, err := http.Post(web.URL+"/offer?stream=live/test", "application/sdp", strings.NewReader(offer))
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}, 1, 10*time.Second)
	if len(mimes) != 1 || mimes[0] != "video/H264" {
		t.Fatalf("media on %v", mimes)
	}
}
