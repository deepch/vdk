//go:build ffmpeg

package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/example/internal/testmedia"
)

// The G.711 track of a camera becomes AAC, which MP4 and FLV carry; video
// is copied.
func TestALawToAAC(t *testing.T) {
	vcd, video := testmedia.Video(t)
	var audio []av.Packet
	for i := 0; i < 100; i++ { // 2 s of silence
		audio = append(audio, av.Packet{Data: make([]byte, 160), Time: time.Duration(i) * 20 * time.Millisecond, Duration: 20 * time.Millisecond})
	}
	dir := t.TempDir()
	in := testmedia.Write(t, filepath.Join(dir, "cam.mkv"), []av.CodecData{vcd, codec.NewPCMAlawCodecData()}, testmedia.Interleave(video, audio))
	for _, name := range []string{"out.mp4", "out.flv"} {
		out := filepath.Join(dir, name)
		if err := run(in, out, 32000); err != nil {
			t.Fatal(err)
		}
		codecs, pkts := testmedia.ReadFile(t, out)
		if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
			t.Fatalf("%s: codecs %v", name, codecs)
		}
		a := codecs[1].(av.AudioCodecData)
		if a.SampleRate() != 8000 || a.ChannelLayout() != av.CH_MONO {
			t.Fatalf("%s: AAC %d Hz %v", name, a.SampleRate(), a.ChannelLayout())
		}
		// 16000 samples are 15 AAC frames; the encoder keeps the last
		// one or two.
		if v, n, _ := testmedia.Count(codecs, pkts); v != 50 || n < 12 || n > 15 {
			t.Fatalf("%s: %d video, %d audio packets", name, v, n)
		}
	}
}

// AAC is copied as it is.
func TestCopyAAC(t *testing.T) {
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mkv")
	out := filepath.Join(dir, "out.mp4")
	if err := run(in, out, 64000); err != nil {
		t.Fatal(err)
	}
	_, want := testmedia.ReadFile(t, in)
	codecs, pkts := testmedia.ReadFile(t, out)
	if len(codecs) != 2 || codecs[1].Type() != av.AAC || len(pkts) != len(want) {
		t.Fatalf("codecs %v, %d packets, want %d", codecs, len(pkts), len(want))
	}
}
