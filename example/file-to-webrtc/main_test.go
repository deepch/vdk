package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	// H.264 with 8 kHz A-law, which WebRTC carries as PCMA.
	vcd, video := testmedia.Video(t)
	var audio []av.Packet
	for i := 0; i < 100; i++ {
		audio = append(audio, av.Packet{Data: make([]byte, 160), Time: time.Duration(i) * 20 * time.Millisecond, Duration: 20 * time.Millisecond})
	}
	file := testmedia.Write(t, t.TempDir()+"/clip.mkv", []av.CodecData{vcd, codec.NewPCMAlawCodecData()}, testmedia.Interleave(video, audio))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go run(ctx, file, ln)
	time.Sleep(200 * time.Millisecond)

	mimes := testmedia.WebRTCPlay(t, func(offer string) (string, error) {
		res, err := http.Post("http://"+ln.Addr().String()+"/offer", "application/sdp", strings.NewReader(offer))
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}, 2, 10*time.Second)
	slices.Sort(mimes)
	if !slices.Equal(mimes, []string{"audio/PCMA", "video/H264"}) {
		t.Fatalf("media on %v", mimes)
	}
}
