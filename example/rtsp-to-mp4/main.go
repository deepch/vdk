// Command rtsp-to-mp4 records an RTSP stream into an MP4 file. Recording
// starts at a key frame; tracks format/mp4 does not write (H.265, Opus)
// are dropped; G.711 is kept. It stops after -d or on Ctrl+C and always writes the MP4 index.
//
//	go run ./example/rtsp-to-mp4 -d 30s -o clip.mp4 rtsp://user:pass@192.168.1.10/stream
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mp4"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	dur := flag.Duration("d", 10*time.Second, "length of the recording (0: until Ctrl+C)")
	out := flag.String("o", "out.mp4", "output file")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-mp4 [-d 10s] [-o out.mp4] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), *out, *dur); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s", *out)
}

func run(ctx context.Context, url, out string, dur time.Duration) error {
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	// Ctrl+C closes the connection, which ends a blocked ReadPacket.
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}

	// Keep the tracks MP4 supports; idx maps source to output index.
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mp4.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		} else {
			log.Printf("track %d: %v is not supported in MP4, dropped", i, s.Type())
		}
	}
	if len(keep) == 0 {
		return fmt.Errorf("no track MP4 can hold")
	}

	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	dst := mp4.NewMuxer(f)
	if err := dst.WriteHeader(keep); err != nil {
		return err
	}

	var started bool
	var t0 time.Duration
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if ctx.Err() != nil {
				break // Ctrl+C: finish the file
			}
			return err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if !started {
			if !pkt.IsKeyFrame {
				continue // a recording must start with a decodable picture
			}
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		pkt.Time -= t0
		if pkt.Time < 0 {
			continue // audio from before the first key frame
		}
		if dur > 0 && pkt.Time >= dur {
			break
		}
		if err := dst.WritePacket(pkt); err != nil {
			return err
		}
	}
	if err := dst.WriteTrailer(); err != nil { // writes the moov index
		return err
	}
	return f.Close()
}
