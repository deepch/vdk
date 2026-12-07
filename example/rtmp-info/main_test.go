package main

import (
	"bytes"
	"net"
	"strings"
	"testing"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/rtmp"
)

// serve starts an RTMP server that plays the clip to every client.
func serve(t *testing.T) string {
	codecs, pkts := testmedia.Clip(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	srv := &rtmp.Server{Addr: addr, HandlePlay: func(c *rtmp.Conn) {
		defer c.Close()
		if c.WriteHeader(codecs) != nil {
			return
		}
		for _, p := range pkts {
			if c.WritePacket(p) != nil {
				return
			}
		}
		c.WriteTrailer()
	}}
	go srv.ListenAndServe()
	testmedia.WaitTCP(t, addr)
	return "rtmp://" + addr + "/live/test"
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(&out, serve(t), 1000); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"track 0: H264 160x96", "track 1: AAC 48000 Hz", "track 0: 50 packets", "5 key frames", "received"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
