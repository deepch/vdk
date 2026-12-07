// Command file-concat joins media files with the same codecs into one,
// without re-encoding: e.g. the hourly files of a recorder into a day. Each
// file continues the timeline where the previous one ended. Files with
// different codec parameters (resolution, SPS/PPS) cannot be joined into
// one track and are rejected.
//
//	go run ./example/file-concat -o day.mkv rec/2026-12-06T*.mkv
package main

import (
	"errors"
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
	out := flag.String("o", "out.mkv", "output file")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-concat -o out.mkv input1 input2 ...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*out, flag.Args()); err != nil {
		log.Fatal(err)
	}
}

func run(out string, inputs []string) error {
	format.RegisterAll()
	var dst av.MuxCloser
	var codecs []av.CodecData
	var offset time.Duration // where the next file starts on the output timeline
	for _, in := range inputs {
		src, err := avutil.Open(in)
		if err != nil {
			return err
		}
		streams, err := src.Streams()
		if err != nil {
			src.Close()
			return fmt.Errorf("%s: %w", in, err)
		}
		if dst == nil {
			codecs = streams
			if dst, err = avutil.Create(out); err != nil {
				src.Close()
				return err
			}
			defer dst.Close()
			if err := dst.WriteHeader(codecs); err != nil {
				src.Close()
				return err
			}
		} else if !avutil.Equal(codecs, streams) {
			src.Close()
			return fmt.Errorf("%s: codecs differ from %s", in, inputs[0])
		}
		end, err := appendFile(dst, src, offset)
		src.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", in, err)
		}
		log.Printf("%s: %v .. %v", in, offset, end)
		offset = end
	}
	if dst == nil {
		return errors.New("no input")
	}
	if err := dst.WriteTrailer(); err != nil {
		return err
	}
	return dst.Close()
}

// appendFile copies src shifted to start at offset and returns where the
// output timeline ends.
func appendFile(dst av.PacketWriter, src av.PacketReader, offset time.Duration) (time.Duration, error) {
	end := offset
	first := true
	var t0, frame time.Duration
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return end, err
		}
		if first {
			t0, first = pkt.Time, false
		}
		pkt.Time = offset + pkt.Time - t0
		if err := dst.WritePacket(pkt); err != nil {
			return end, err
		}
		d := pkt.Duration
		if d == 0 {
			d = max(frame, time.Millisecond)
		}
		frame = d
		end = max(end, pkt.Time+d)
	}
	return end, nil
}
