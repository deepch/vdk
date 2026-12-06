// Command rtsp-timelapse builds a time-lapse video from an RTSP camera
// without decoding anything: every -every it takes the next key frame and
// appends it to the output as one frame at -fps. Key frames decode on their
// own, so the result plays anywhere. A day at one frame a minute is a
// one-minute video at 24 fps.
//
//	go run ./example/rtsp-timelapse -every 1m -fps 24 -o day.mkv rtsp://192.168.1.10/stream
//
// Stop with Ctrl+C or -frames; the file is finished either way.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/rtsp"
)

type config struct {
	out    string
	every  time.Duration
	fps    int
	frames int
}

func main() {
	var cfg config
	flag.StringVar(&cfg.out, "o", "timelapse.mkv", "output file (.mkv, .mp4 or .ts)")
	flag.DurationVar(&cfg.every, "every", 10*time.Second, "take a frame this often (camera time)")
	flag.IntVar(&cfg.fps, "fps", 25, "frame rate of the output")
	flag.IntVar(&cfg.frames, "frames", 0, "stop after this many frames (0: until Ctrl+C)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-timelapse [-every 10s] [-fps 25] [-frames 0] [-o timelapse.mkv] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || cfg.fps <= 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	n, err := run(ctx, flag.Arg(0), cfg)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d frames to %s", n, cfg.out)
}

func run(ctx context.Context, url string, cfg config) (int, error) {
	format.RegisterAll()
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	src.DisableAudio = true
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return 0, err
	}
	video := -1
	for i, s := range streams {
		if s.Type().IsVideo() {
			video = i
			break
		}
	}
	if video < 0 {
		return 0, errors.New("no video track")
	}

	dst, err := avutil.Create(cfg.out)
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	if err := dst.WriteHeader([]av.CodecData{streams[video]}); err != nil {
		return 0, err
	}

	frameDur := time.Second / time.Duration(cfg.fps)
	n := 0
	var next time.Duration // camera time of the next frame to take
	for cfg.frames == 0 || n < cfg.frames {
		pkt, err := src.ReadPacket()
		if errors.Is(err, rtsp.ErrCodecDataChange) {
			log.Print("codec parameters changed; stopping")
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return n, err
		}
		if int(pkt.Idx) != video || !pkt.IsKeyFrame || pkt.Time < next {
			continue
		}
		next = pkt.Time + cfg.every
		out := av.Packet{
			Idx:        0,
			IsKeyFrame: true,
			Data:       pkt.Data,
			Time:       time.Duration(n) * frameDur,
			Duration:   frameDur,
		}
		if err := dst.WritePacket(out); err != nil {
			return n, err
		}
		n++
		log.Printf("frame %d", n)
	}
	if err := dst.WriteTrailer(); err != nil {
		return n, err
	}
	return n, dst.Close()
}
