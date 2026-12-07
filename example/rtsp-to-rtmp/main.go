// Command rtsp-to-rtmp restreams an RTSP camera to an RTMP server: YouTube
// Live, Twitch, nginx-rtmp, SRS, MediaMTX or the rtmp-server example.
// Video is copied, not re-encoded; H.265 goes out as Enhanced RTMP. Opus
// audio is dropped (FLV has no Opus), and so is G.711 unless -g711 is
// given: YouTube and Twitch expect AAC (see ffmpeg-transcode to turn it
// into AAC), while ffmpeg and the rtmp-server example take G.711 as it is.
//
//	go run ./example/rtsp-to-rtmp rtsp://192.168.1.10/stream rtmp://a.rtmp.youtube.com/live2/KEY
//	go run ./example/rtsp-to-rtmp -g711 rtsp://192.168.1.10/stream rtmp://localhost/live/cam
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
	"github.com/deepch/vdk/format/rtmp"
	"github.com/deepch/vdk/format/rtsp"
)

var g711 = flag.Bool("g711", false, "send G.711 audio too (not for YouTube or Twitch)")

func main() {
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-rtmp [-g711] rtsp://camera rtmp://server/app/stream")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), flag.Arg(1)); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, from, to string) error {
	src, err := rtsp.DialTimeout(from, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	idx := make([]int8, len(streams))
	var codecs []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		switch t := s.Type(); {
		case (t == av.PCM_ALAW || t == av.PCM_MULAW) && !*g711:
			log.Printf("track %d: %v dropped (use -g711 to send it)", i, t)
		case slices.Contains(rtmp.CodecTypes, t):
			idx[i] = int8(len(codecs))
			codecs = append(codecs, s)
		default:
			log.Printf("track %d: %v cannot be sent over RTMP, dropped", i, t)
		}
	}

	dst, err := rtmp.DialTimeout(to, 10*time.Second)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.WriteHeader(codecs); err != nil { // connect, publish, sequence headers
		return err
	}
	defer context.AfterFunc(ctx, func() { src.Close() })()
	log.Printf("publishing to %s", to)

	start := time.Now()
	var t0 time.Duration
	started := false
	for {
		pkt, err := src.ReadPacket()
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
		if err := dst.WritePacket(pkt); err != nil {
			return err
		}
	}
	log.Printf("sent %d bytes in %v", dst.TxBytes(), time.Since(start).Round(time.Second))
	return dst.WriteTrailer()
}
