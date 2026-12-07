// Command rtsp-to-mkv records an RTSP stream into Matroska. Unlike MP4,
// Matroska holds H.265 and Opus (and G.711), so most camera streams fit as
// they are. With -o - the stream goes to stdout as live Matroska, every frame
// flushed at once, ready for a player:
//
//	go run ./example/rtsp-to-mkv -o cam.mkv rtsp://user:pass@192.168.1.10/stream
//	go run ./example/rtsp-to-mkv -o - rtsp://192.168.1.10/stream | ffplay -
//
// A file gets Cues (seek index) and a duration when the recording ends
// after -d, on Ctrl+C, or when the camera changes its codec parameters.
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
	"slices"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mkv"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	dur := flag.Duration("d", 0, "length of the recording (0: until Ctrl+C)")
	out := flag.String("o", "out.mkv", "output file, - for stdout")
	noAudio := flag.Bool("noaudio", false, "record video only")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-mkv [-d 0] [-o out.mkv|-] [-noaudio] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var w io.Writer = os.Stdout // a pipe: live Matroska
	if *out != "-" {
		f, err := os.Create(*out) // seekable: a file with Cues
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		w = f
	}
	if err := run(ctx, flag.Arg(0), w, *dur, *noAudio); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, url string, w io.Writer, dur time.Duration, noAudio bool) error {
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	src.DisableAudio = noAudio
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}

	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mkv.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		} else {
			log.Printf("track %d: %v is not supported in Matroska, dropped", i, s.Type())
		}
	}

	dst := mkv.NewMuxer(w)
	if err := dst.WriteHeader(keep); err != nil {
		return err
	}
	log.Printf("recording %d tracks (live: %v)", len(keep), dst.Live())

	var started bool
	var t0 time.Duration
	for {
		pkt, err := src.ReadPacket()
		if errors.Is(err, rtsp.ErrCodecDataChange) {
			// Matroska cannot change tracks mid-file: end it here.
			log.Print("codec parameters changed, closing the file")
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if !started {
			if !pkt.IsKeyFrame {
				continue
			}
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		if pkt.Time -= t0; pkt.Time < 0 {
			continue
		}
		if dur > 0 && pkt.Time >= dur {
			break
		}
		if err := dst.WritePacket(pkt); err != nil {
			return err // e.g. the player on stdout went away
		}
	}
	return dst.WriteTrailer() // Cues, SeekHead and duration for a file
}
