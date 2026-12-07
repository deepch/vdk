// Command file-remux converts between containers without re-encoding, like
// ffmpeg -i in -c copy out: the extensions pick the formats. Tracks the
// output cannot hold are dropped with a message; -vn and -an drop all
// video or audio.
//
//	go run ./example/file-remux clip.ts clip.mp4
//	go run ./example/file-remux camera.mkv camera.flv
//	go run ./example/file-remux -vn clip.mp4 sound.aac
//	go run ./example/file-remux rtsp://192.168.1.10/stream live.ts   # Ctrl+C to stop
//
// Inputs: .mp4 .ts .flv .mkv .webm .aac and rtsp:// rtmp:// dvrip:// URLs.
// Outputs: .mp4 (H.264, AAC, G.711), .ts (H.264, H.265, AAC), .flv (H.264,
// H.265, AAC, G.711), .mkv (H.264, H.265, AAC, G.711, PCM, Opus), .aac (AAC).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/flv"
	"github.com/deepch/vdk/format/mkv"
	"github.com/deepch/vdk/format/mp4"
	"github.com/deepch/vdk/format/ts"
)

// outputs lists what each output container holds.
var outputs = map[string][]av.CodecType{
	".mp4": mp4.CodecTypes,
	".ts":  ts.CodecTypes,
	".flv": flv.CodecTypes,
	".mkv": mkv.CodecTypes,
	".aac": {av.AAC},
}

func main() {
	noVideo := flag.Bool("vn", false, "drop video")
	noAudio := flag.Bool("an", false, "drop audio")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-remux [-vn] [-an] input output")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	n, err := run(ctx, flag.Arg(0), flag.Arg(1), *noVideo, *noAudio)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d packets to %s", n, flag.Arg(1))
}

func run(ctx context.Context, in, out string, noVideo, noAudio bool) (int, error) {
	format.RegisterAll()
	types := outputs[strings.ToLower(filepath.Ext(out))]
	if types == nil {
		return 0, fmt.Errorf("unknown output format %q", filepath.Ext(out))
	}
	src, err := avutil.Open(in)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	// Live sources block in ReadPacket; closing them ends it.
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return 0, err
	}

	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		switch {
		case noVideo && s.Type().IsVideo(), noAudio && s.Type().IsAudio():
		case !slices.Contains(types, s.Type()):
			log.Printf("track %d: %v does not fit in %s, dropped", i, s.Type(), filepath.Ext(out))
		default:
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		}
	}
	if len(keep) == 0 {
		return 0, errors.New("no track left to write")
	}

	dst, err := avutil.Create(out)
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	if err := dst.WriteHeader(keep); err != nil {
		return 0, err
	}
	n := 0
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF || err != nil && ctx.Err() != nil {
			break
		}
		if err != nil {
			return n, err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		pkt.Idx = idx[pkt.Idx]
		if err := dst.WritePacket(pkt); err != nil {
			return n, err
		}
		n++
	}
	if err := dst.WriteTrailer(); err != nil {
		return n, err
	}
	return n, dst.Close()
}
