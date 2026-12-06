package main

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/ts"
)

func TestRun(t *testing.T) {
	ln, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{}), ln.LocalAddr().String())
	}()

	var stream bytes.Buffer
	buf := make([]byte, 2048)
	ln.SetReadDeadline(time.Now().Add(5 * time.Second))
	for stream.Len() < 20000 {
		n, err := ln.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if n%188 != 0 || buf[0] != 0x47 {
			t.Fatalf("datagram of %d bytes starting with %x", n, buf[0])
		}
		stream.Write(buf[:n])
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	d := ts.NewDemuxer(&stream)
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 2 || codecs[0].Type() != av.H264 {
		t.Fatalf("codecs %v", codecs)
	}
	pkt, err := d.ReadPacket()
	if err != nil || !pkt.IsKeyFrame && pkt.Idx == 0 {
		t.Fatalf("first packet %v %v", pkt.IsKeyFrame, err)
	}
}
