// Command file-to-fmp4 writes fragmented MP4 (CMAF) with format/fmp4: an
// init segment (ftyp, moov) followed by one moof+mdat fragment per GOP.
// Fragmented MP4 plays while it is still being written and is what MSE,
// DASH and HLS consume. Unlike format/mp4 it carries H.265 and Opus too.
//
// A sample's duration is the distance to the next one, so the fragmenter
// holds the newest packet of each track back: the very last frame of the
// input is not written.
//
//	go run ./example/file-to-fmp4 camera.mkv camera.mp4        # one file
//	go run ./example/file-to-fmp4 -split out camera.mkv         # out/init.mp4 + out/1.m4s ...
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/fmp4"
)

func main() {
	split := flag.String("split", "", "write init.mp4 and one .m4s per fragment into this directory")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-to-fmp4 input output.mp4 | file-to-fmp4 -split dir input")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch {
	case *split != "" && flag.NArg() == 1:
		err = run(flag.Arg(0), "", *split)
	case *split == "" && flag.NArg() == 2:
		err = run(flag.Arg(0), flag.Arg(1), "")
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// run writes either one file (out) or a directory of segments (dir).
func run(in, out, dir string) error {
	format.RegisterAll()
	src, err := avutil.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	frag, err := fmp4.NewMovie(streams) // needs a video track
	if err != nil {
		return err
	}
	_, _, initSeg := frag.MovieHeader()

	// write sends the init segment or fragment n to its destination.
	var write func(n int, b []byte) error
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		write = func(n int, b []byte) error {
			name := "init.mp4"
			if n > 0 {
				name = fmt.Sprintf("%d.m4s", n)
				frag.NewSegment() // every segment file starts with styp
			}
			return os.WriteFile(filepath.Join(dir, name), b, 0o644)
		}
	} else {
		f, err := os.Create(out)
		if err != nil {
			return err
		}
		defer f.Close()
		write = func(_ int, b []byte) error {
			_, err := f.Write(b)
			return err
		}
	}
	if err := write(0, initSeg); err != nil {
		return err
	}

	n := 0
	flush := func() error {
		f, err := frag.Fragment()
		if err != nil || len(f.Bytes) == 0 {
			return err
		}
		n++
		return write(n, f.Bytes)
	}
	video := -1
	for i, s := range streams {
		if s.Type().IsVideo() {
			video = i
			break
		}
	}
	for {
		pkt, err := src.ReadPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		// A new GOP closes the fragment before it.
		if int(pkt.Idx) == video && pkt.IsKeyFrame {
			if err := flush(); err != nil {
				return err
			}
		}
		if err := frag.WritePacket(pkt); err != nil {
			return err
		}
	}
	if err := flush(); err != nil {
		return err
	}
	log.Printf("wrote init segment and %d fragments", n)
	return nil
}
