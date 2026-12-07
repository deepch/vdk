// Command file-info prints the tracks of a media file and statistics of
// its packets: duration, frame rate, GOP length and bitrate per track.
//
// Any input avutil can open works: .mp4, .ts, .flv, .mkv, .webm, .aac files
// and rtsp://, rtmp:// or dvrip:// URLs (use -n to stop a live stream).
//
//	go run ./example/file-info clip.mp4
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
)

func main() {
	n := flag.Int("n", 0, "stop after this many packets (0: read to the end)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-info [-n packets] file-or-url")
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

type stat struct {
	packets, keys int
	bytes         int64
	first, last   time.Duration
	lastDur       time.Duration
}

func run(w io.Writer, input string, limit int) error {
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
	fmt.Fprintf(w, "input: %s\n", input)
	for i, s := range streams {
		fmt.Fprintf(w, "track %d: %s\n", i, describe(s))
	}

	stats := make([]stat, len(streams))
	for i := 0; limit == 0 || i < limit; i++ {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if int(pkt.Idx) >= len(stats) {
			continue
		}
		s := &stats[pkt.Idx]
		if s.packets == 0 {
			s.first = pkt.Time
		}
		s.packets++
		s.bytes += int64(len(pkt.Data))
		s.last, s.lastDur = pkt.Time, pkt.Duration
		if pkt.IsKeyFrame {
			s.keys++
		}
	}

	for i, s := range stats {
		if s.packets == 0 {
			fmt.Fprintf(w, "track %d: no packets\n", i)
			continue
		}
		// The last packet lasts as long as the average one before it.
		span := s.last - s.first
		if s.lastDur > 0 {
			span += s.lastDur
		} else if s.packets > 1 {
			span += span / time.Duration(s.packets-1)
		}
		line := fmt.Sprintf("track %d: %d packets, %v", i, s.packets, span.Round(time.Millisecond))
		if sec := span.Seconds(); sec > 0 {
			line += fmt.Sprintf(", %.1f/s, %.0f kbit/s", float64(s.packets)/sec, float64(s.bytes)*8/sec/1000)
		}
		if streams[i].Type().IsVideo() && s.keys > 0 {
			line += fmt.Sprintf(", %d key frames (GOP %d)", s.keys, s.packets/s.keys)
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

// describe prints a codec with its parameters and RFC 6381 tag, when known.
func describe(c av.CodecData) string {
	var s string
	switch c := c.(type) {
	case av.VideoCodecData:
		s = fmt.Sprintf("%v %dx%d", c.Type(), c.Width(), c.Height())
	case av.AudioCodecData:
		s = fmt.Sprintf("%v %d Hz %v", c.Type(), c.SampleRate(), c.ChannelLayout())
	default:
		s = c.Type().String()
	}
	if t, ok := c.(interface{ Tag() string }); ok {
		s += " (" + t.Tag() + ")"
	}
	return s
}
