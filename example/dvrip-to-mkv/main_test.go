package main

import (
	"context"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/dvrip"
)

func TestRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	files, err := run(ctx, testmedia.DVRIPDevice(t), t.TempDir(), "cam", dvrip.Options{})
	if err != nil || len(files) != 1 {
		t.Fatalf("%v: %v", files, err)
	}
	codecs, pkts := testmedia.ReadFile(t, files[0])
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.PCM_ALAW {
		t.Fatalf("codecs %v", codecs)
	}
	video, audio, keys := testmedia.Count(codecs, pkts)
	if video < 45 || audio < 20 || keys != 5 || !pkts[0].IsKeyFrame {
		t.Fatalf("%d video, %d audio, %d keys", video, audio, keys)
	}
}
