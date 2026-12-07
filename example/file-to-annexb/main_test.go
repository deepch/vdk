package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name   string
		codec  av.CodecType
		frames int
	}{{"h264.mkv", av.H264, 50}, {"h265.mkv", av.H265, 10}} {
		var in string
		if tc.codec == av.H264 {
			in = testmedia.WriteFile(t, dir, tc.name)
		} else {
			cd, pkts := testmedia.VideoH265(t)
			in = testmedia.Write(t, filepath.Join(dir, tc.name), []av.CodecData{cd}, pkts)
		}
		var out bytes.Buffer
		n, codec, err := run(in, &out, 0)
		if err != nil || codec != tc.codec || n != tc.frames {
			t.Fatalf("%s: %d frames of %v: %v", tc.name, n, codec, err)
		}
		if _, typ := h264parser.SplitNALUs(out.Bytes()); typ != h264parser.NALU_ANNEXB {
			t.Fatal("not Annex B")
		}
		if _, err := exec.LookPath("ffprobe"); err != nil {
			continue
		}
		format := map[av.CodecType]string{av.H264: "h264", av.H265: "hevc"}[codec]
		cmd := exec.Command("ffprobe", "-v", "error", "-f", format, "-count_frames", "-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", "-")
		cmd.Stdin = &out
		got, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(got)) != fmt.Sprint(tc.frames) {
			t.Fatalf("%s: ffprobe %v: %s", tc.name, err, got)
		}
	}
}
