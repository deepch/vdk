// Command rtsp-snapshot saves one picture of an RTSP camera. It waits for
// the next key frame, wraps it with the parameter sets into an Annex B
// elementary stream and lets the ffmpeg command line decode it to JPEG or
// PNG. No cgo is involved; with -o name.h264 (or .h265) the key frame is
// saved as it is and ffmpeg is not needed.
//
//	go run ./example/rtsp-snapshot -o snap.jpg rtsp://192.168.1.10/stream
//	go run ./example/rtsp-snapshot -o snap.jpg -width 320 rtsp://...  # thumbnail
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	out := flag.String("o", "snapshot.jpg", "output: .jpg, .png, or .h264/.h265 for the raw key frame")
	width := flag.Int("width", 0, "scale to this width, keeping the aspect ratio (0: original)")
	timeout := flag.Duration("timeout", 15*time.Second, "give up after this long")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-snapshot [-o snapshot.jpg] [-width 0] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if err := run(ctx, flag.Arg(0), *out, *width); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s", *out)
}

func run(ctx context.Context, url, out string, width int) error {
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	src.DisableAudio = true
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	frame, codec, err := keyFrame(src, streams)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("no key frame: %w", ctx.Err())
		}
		return err
	}

	switch strings.ToLower(filepath.Ext(out)) {
	case ".h264", ".h265", ".264", ".265", ".hevc":
		return os.WriteFile(out, frame, 0o644)
	}
	input := "h264"
	if codec == av.H265 {
		input = "hevc"
	}
	args := []string{"-v", "error", "-y", "-f", input, "-i", "-", "-frames:v", "1"}
	if width > 0 {
		args = append(args, "-vf", "scale="+strconv.Itoa(width)+":-2")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, out)...)
	cmd.Stdin = bytes.NewReader(frame)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg: %v: %s", err, msg)
	}
	return nil
}

// keyFrame reads until the first video key frame and returns it in Annex B
// with the parameter sets in front, a stream any decoder can start with.
func keyFrame(src av.Demuxer, streams []av.CodecData) ([]byte, av.CodecType, error) {
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			return nil, 0, err
		}
		if !pkt.IsKeyFrame {
			continue
		}
		var params [][]byte
		switch c := streams[pkt.Idx].(type) {
		case h264parser.CodecData:
			params = [][]byte{c.SPS(), c.PPS()}
		case h265parser.CodecData:
			params = [][]byte{c.VPS(), c.SPS(), c.PPS()}
		default:
			continue
		}
		nalus, _ := h264parser.SplitNALUs(pkt.Data) // AVCC or Annex B
		var b []byte
		for _, n := range append(params, nalus...) {
			b = append(append(b, 0, 0, 0, 1), n...)
		}
		return b, streams[pkt.Idx].Type(), nil
	}
}
