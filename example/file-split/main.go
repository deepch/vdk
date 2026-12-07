// Command file-split cuts a media file into pieces of about -segment each,
// without re-encoding. Every piece starts at a key frame, so it plays on
// its own, and its timeline starts at 0. Useful to upload a long recording
// in parts or to feed a tool that wants short clips.
//
//	go run ./example/file-split -segment 5m -o part-%03d.mp4 recording.mkv
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
)

func main() {
	segment := flag.Duration("segment", time.Minute, "minimum length of a piece; it ends at the next key frame")
	pattern := flag.String("o", "part-%03d.mkv", "output name pattern with one %d")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-split [-segment 1m] [-o part-%03d.mkv] input")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	files, err := run(flag.Arg(0), *pattern, *segment)
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range files {
		fmt.Println(f)
	}
}

func run(in, pattern string, segment time.Duration) ([]string, error) {
	format.RegisterAll()
	if segment <= 0 {
		return nil, errors.New("-segment must be positive")
	}
	src, err := avutil.Open(in)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return nil, err
	}
	hasVideo := slices.ContainsFunc(streams, func(c av.CodecData) bool { return c.Type().IsVideo() })

	var files []string
	var dst av.MuxCloser
	var start time.Duration
	finish := func() error {
		if dst == nil {
			return nil
		}
		err := errors.Join(dst.WriteTrailer(), dst.Close())
		dst = nil
		return err
	}
	defer func() {
		if dst != nil {
			dst.Close()
		}
	}()
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return files, err
		}
		cut := !hasVideo || streams[pkt.Idx].Type().IsVideo() && pkt.IsKeyFrame
		if cut && (dst == nil || pkt.Time-start >= segment) {
			if err := finish(); err != nil {
				return files, err
			}
			name := fmt.Sprintf(pattern, len(files)+1)
			if dst, err = avutil.Create(name); err != nil {
				return files, err
			}
			if err := dst.WriteHeader(streams); err != nil {
				return files, err
			}
			files = append(files, name)
			start = pkt.Time
		}
		if dst == nil {
			continue // before the first key frame
		}
		if pkt.Time -= start; pkt.Time < 0 {
			continue
		}
		if err := dst.WritePacket(pkt); err != nil {
			return files, err
		}
	}
	return files, finish()
}
