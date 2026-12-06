// Command h264-nalus lists the NAL units of every video frame: type, size
// and, for H.264 slices, the slice type (I, P, B). It reads the video track
// of any container (.mp4, .ts, .flv, .mkv, rtsp://...) or a raw Annex B
// elementary stream (.h264, .264, .h265, .265, .hevc).
//
// Use it to see where SPS/PPS, SEI and IDR frames sit, whether a camera
// sends B-frames, or how many slices make up a picture.
//
//	go run ./example/h264-nalus -n 10 clip.mp4
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format"
)

func main() {
	n := flag.Int("n", 0, "stop after this many frames (0: all)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: h264-nalus [-n frames] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *n); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, input string, limit int) error {
	switch strings.ToLower(filepath.Ext(input)) {
	case ".h264", ".264", ".avc":
		return annexB(w, input, false, limit)
	case ".h265", ".265", ".hevc":
		return annexB(w, input, true, limit)
	}
	format.RegisterAll()
	src, err := avutil.Open(input)
	if err != nil {
		return err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	video := -1
	for i, s := range streams {
		if s.Type() == av.H264 || s.Type() == av.H265 {
			video = i
			break
		}
	}
	if video < 0 {
		return errors.New("no H.264 or H.265 track")
	}
	hevc := streams[video].Type() == av.H265
	for i := 0; limit == 0 || i < limit; {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if int(pkt.Idx) != video {
			continue
		}
		nalus, _ := h264parser.SplitNALUs(pkt.Data) // AVCC or Annex B
		key := ""
		if pkt.IsKeyFrame {
			key = " key"
		}
		fmt.Fprintf(w, "frame %d %.3fs%s:%s\n", i, pkt.Time.Seconds(), key, describe(nalus, hevc))
		i++
	}
	return nil
}

// annexB prints an elementary stream; access unit delimiters split frames.
func annexB(w io.Writer, name string, hevc bool, limit int) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	nalus, typ := h264parser.SplitNALUs(b)
	if typ != h264parser.NALU_ANNEXB {
		return errors.New("not an Annex B stream (no start codes)")
	}
	frame := 0
	var au [][]byte
	flush := func() {
		if len(au) > 0 && (limit == 0 || frame < limit) {
			fmt.Fprintf(w, "frame %d:%s\n", frame, describe(au, hevc))
			frame++
		}
		au = au[:0]
	}
	for _, n := range nalus {
		aud := n[0]&0x1f == h264parser.NALU_AUD
		if hevc {
			aud = (n[0]>>1)&0x3f == 35
		}
		if aud {
			flush()
		}
		au = append(au, n)
	}
	flush()
	return nil
}

func describe(nalus [][]byte, hevc bool) string {
	var b strings.Builder
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		if hevc {
			fmt.Fprintf(&b, " %s(%d)", h265Name((n[0]>>1)&0x3f), len(n))
			continue
		}
		typ := n[0] & 0x1f
		name := h264Names[typ]
		if name == "" {
			name = fmt.Sprintf("type%d", typ)
		}
		if typ == 1 || typ == 5 {
			if st, err := h264parser.ParseSliceHeaderFromNALU(n); err == nil {
				name += "/" + st.String()
			}
		}
		fmt.Fprintf(&b, " %s(%d)", name, len(n))
	}
	return b.String()
}

var h264Names = map[byte]string{
	1: "slice", 5: "IDR", 6: "SEI", 7: "SPS", 8: "PPS", 9: "AUD", 10: "EOS", 12: "filler",
}

func h265Name(typ byte) string {
	switch {
	case typ <= 9:
		return "slice"
	case typ >= 16 && typ <= 18:
		return "BLA"
	case typ == 19 || typ == 20:
		return "IDR"
	case typ == 21:
		return "CRA"
	case typ == 32:
		return "VPS"
	case typ == 33:
		return "SPS"
	case typ == 34:
		return "PPS"
	case typ == 35:
		return "AUD"
	case typ == 39 || typ == 40:
		return "SEI"
	}
	return fmt.Sprintf("type%d", typ)
}
