package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func needFFmpeg(t *testing.T, encoders ...string) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	out, _ := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output()
	for _, e := range encoders {
		if !strings.Contains(string(out), " "+e+" ") {
			t.Skipf("ffmpeg has no %s", e)
		}
	}
}

func TestScale(t *testing.T) {
	needFFmpeg(t, "libx264")
	dir := t.TempDir()
	in := testmedia.WriteFile(t, dir, "in.mkv")
	out := filepath.Join(dir, "out.mp4")
	if err := run(context.Background(), in, out, config{vcodec: "libx264", acodec: "copy", width: 80, preset: "ultrafast"}); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, out)
	v, ok := codecs[0].(av.VideoCodecData)
	if !ok || v.Width() != 80 || v.Height() != 48 {
		t.Fatalf("codecs %v", codecs)
	}
	if video, audio, _ := testmedia.Count(codecs, pkts); video != 50 || audio < 90 {
		t.Fatalf("%d video, %d audio", video, audio)
	}
}

// G.711 from a camera becomes AAC, which MP4 and RTMP can carry.
func TestALawToAAC(t *testing.T) {
	needFFmpeg(t, "aac")
	vcd, video := testmedia.Video(t)
	var audio []av.Packet
	for i := 0; i < 100; i++ {
		audio = append(audio, av.Packet{Data: make([]byte, 160), Time: time.Duration(i) * 20 * time.Millisecond, Duration: 20 * time.Millisecond})
	}
	dir := t.TempDir()
	in := testmedia.Write(t, filepath.Join(dir, "cam.mkv"), []av.CodecData{vcd, codec.NewPCMAlawCodecData()}, testmedia.Interleave(video, audio))
	out := filepath.Join(dir, "out.flv")
	if err := run(context.Background(), in, out, config{vcodec: "copy", acodec: "aac"}); err != nil {
		t.Fatal(err)
	}
	codecs, _ := testmedia.ReadFile(t, out)
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
		t.Fatalf("codecs %v", codecs)
	}
}
