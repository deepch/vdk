// Command file-to-annexb extracts the video track of a media file or a live
// source as a raw H.264 or H.265 elementary stream (Annex B: NAL units with
// 00 00 00 01 start codes), the input format of hardware decoders, analyzers
// and ffmpeg -f h264. Parameter sets (VPS, SPS, PPS) are written before
// every key frame, so playback can start at any of them.
//
//	go run ./example/file-to-annexb clip.mp4 clip.h264
//	go run ./example/file-to-annexb -n 250 rtsp://192.168.1.10/stream cam.h265
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format"
)

func main() {
	n := flag.Int("n", 0, "stop after this many frames (0: all)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-to-annexb [-n frames] input output.h264|output.h265|-")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	var w io.Writer = os.Stdout
	if flag.Arg(1) != "-" {
		f, err := os.Create(flag.Arg(1))
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		w = f
	}
	frames, codec, err := run(flag.Arg(0), w, *n)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d %v frames", frames, codec)
}

var startCode = []byte{0, 0, 0, 1}

func run(in string, out io.Writer, limit int) (int, av.CodecType, error) {
	format.RegisterAll()
	src, err := avutil.Open(in)
	if err != nil {
		return 0, 0, err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return 0, 0, err
	}
	video := -1
	var params [][]byte
	for i, s := range streams {
		switch c := s.(type) {
		case h264parser.CodecData:
			video, params = i, [][]byte{c.SPS(), c.PPS()}
		case h265parser.CodecData:
			video, params = i, [][]byte{c.VPS(), c.SPS(), c.PPS()}
		default:
			continue
		}
		break
	}
	if video < 0 {
		return 0, 0, errors.New("no H.264 or H.265 track")
	}
	codec := streams[video].Type()

	w := bufio.NewWriter(out)
	n := 0
	started := false
	for limit == 0 || n < limit {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, codec, err
		}
		if int(pkt.Idx) != video {
			continue
		}
		if !started && !pkt.IsKeyFrame {
			continue
		}
		started = true
		nalus, _ := h264parser.SplitNALUs(pkt.Data) // AVCC or Annex B in
		if pkt.IsKeyFrame {
			nalus = append(params, withoutParams(nalus, codec)...)
		}
		for _, nalu := range nalus {
			w.Write(startCode)
			w.Write(nalu)
		}
		n++
	}
	return n, codec, w.Flush()
}

// withoutParams drops in-band parameter sets; the ones from the codec data
// are written instead.
func withoutParams(nalus [][]byte, codec av.CodecType) [][]byte {
	var out [][]byte
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		if codec == av.H264 {
			if t := n[0] & 0x1f; t == h264parser.NALU_SPS || t == h264parser.NALU_PPS {
				continue
			}
		} else if t := (n[0] >> 1) & 0x3f; t >= 32 && t <= 34 {
			continue
		}
		out = append(out, n)
	}
	return out
}
