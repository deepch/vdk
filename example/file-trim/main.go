// Command file-trim cuts a part out of a media file without re-encoding,
// like ffmpeg -ss START -t LENGTH -c copy. The cut starts at the key frame
// at or before START, so the clip begins with a decodable picture, and the
// output timeline starts at 0. MP4 input seeks directly through its index;
// other containers are read up to START.
//
//	go run ./example/file-trim -ss 1m30s -t 20s match.mp4 goal.mp4
//	go run ./example/file-trim -ss 10s recording.mkv rest.mkv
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
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/mp4"
)

func main() {
	start := flag.Duration("ss", 0, "start of the clip")
	length := flag.Duration("t", 0, "length of the clip (0: to the end)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-trim [-ss 0] [-t 0] input output")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), flag.Arg(1), *start, *length); err != nil {
		log.Fatal(err)
	}
}

func open(in string) (av.Demuxer, io.Closer, error) {
	if strings.EqualFold(filepath.Ext(in), ".mp4") {
		f, err := os.Open(in)
		if err != nil {
			return nil, nil, err
		}
		return mp4.NewDemuxer(f), f, nil // has SeekToTime
	}
	d, err := avutil.Open(in)
	return d, d, err
}

func run(in, out string, start, length time.Duration) error {
	format.RegisterAll()
	src, closer, err := open(in)
	if err != nil {
		return err
	}
	defer closer.Close()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	video := -1
	for i, s := range streams {
		if s.Type().IsVideo() {
			video = i
			break
		}
	}

	first := true // the first packet gives the file's start time
	var base time.Duration
	if s, ok := src.(interface{ SeekToTime(time.Duration) error }); ok && start > 0 {
		// MP4: jump to the key frame at or before start. MP4 time
		// starts at 0.
		if err := s.SeekToTime(start); err != nil {
			return err
		}
		first = false
	}

	dst, err := avutil.Create(out)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.WriteHeader(streams); err != nil {
		return err
	}

	// Without an index, remember the packets since the last key frame
	// before start and write them once start is reached.
	var gop []av.Packet
	started := false
	var t0 time.Duration
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if first {
			base, first = pkt.Time, false // files need not start at 0
		}
		rel := pkt.Time - base
		if !started {
			isKey := video < 0 || int(pkt.Idx) == video && pkt.IsKeyFrame
			if isKey {
				gop = gop[:0]
			}
			if len(gop) > 0 || isKey {
				gop = append(gop, pkt)
			}
			if rel < start || len(gop) == 0 {
				continue
			}
			started, t0 = true, gop[0].Time
			for _, p := range gop[:len(gop)-1] {
				if err := write(dst, p, t0); err != nil {
					return err
				}
			}
		}
		if length > 0 && rel >= start+length {
			break
		}
		if err := write(dst, pkt, t0); err != nil {
			return err
		}
	}
	if !started {
		return errors.New("the file ends before -ss")
	}
	if err := dst.WriteTrailer(); err != nil {
		return err
	}
	return dst.Close()
}

func write(dst av.PacketWriter, pkt av.Packet, t0 time.Duration) error {
	if pkt.Time -= t0; pkt.Time < 0 {
		return nil // audio from before the key frame
	}
	return dst.WritePacket(pkt)
}
