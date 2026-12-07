// Command ffmpeg-transcode re-encodes a stream with the ffmpeg command line
// while vdk does the input and output: vdk reads the source (file, rtsp://,
// rtmp://, dvrip://), pipes it to ffmpeg as live Matroska, reads ffmpeg's
// Matroska output back as packets and writes them to any vdk output (file
// or rtmp://). No cgo is needed, and Matroska carries every codec vdk
// knows, so G.711 camera audio can become AAC for browsers or YouTube, H.265
// can become H.264 for browsers, or a 4K stream a small preview.
//
//	go run ./example/ffmpeg-transcode -acodec aac rtsp://cam/stream rtmp://localhost/live/cam
//	go run ./example/ffmpeg-transcode -vcodec libx264 -width 640 -vb 800k big.mkv small.mp4
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/mkv"
)

type config struct {
	vcodec, acodec string // ffmpeg encoder names, "copy" or "none"
	width          int
	vbitrate       string
	preset         string
}

func main() {
	var cfg config
	flag.StringVar(&cfg.vcodec, "vcodec", "copy", "video: copy, libx264, libx265, ... or none")
	flag.StringVar(&cfg.acodec, "acodec", "copy", "audio: copy, aac, libopus, pcm_alaw, ... or none")
	flag.IntVar(&cfg.width, "width", 0, "scale video to this width (needs a video encoder)")
	flag.StringVar(&cfg.vbitrate, "vb", "", "video bitrate, e.g. 1M")
	flag.StringVar(&cfg.preset, "preset", "veryfast", "x264/x265 preset")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: ffmpeg-transcode [-vcodec copy] [-acodec copy] [-width 0] [-vb ''] input output")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), flag.Arg(1), cfg); err != nil {
		log.Fatal(err)
	}
}

// ffmpegArgs builds the command: Matroska from stdin to Matroska on stdout.
func ffmpegArgs(cfg config) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-f", "matroska", "-i", "pipe:0"}
	switch cfg.vcodec {
	case "none":
		args = append(args, "-vn")
	case "copy":
		args = append(args, "-c:v", "copy")
	default:
		args = append(args, "-c:v", cfg.vcodec, "-bf", "0")
		if cfg.vcodec == "libx264" || cfg.vcodec == "libx265" {
			args = append(args, "-preset", cfg.preset, "-tune", "zerolatency", "-pix_fmt", "yuv420p")
		}
		if cfg.width > 0 {
			args = append(args, "-vf", "scale="+strconv.Itoa(cfg.width)+":-2")
		}
		if cfg.vbitrate != "" {
			args = append(args, "-b:v", cfg.vbitrate)
		}
	}
	switch cfg.acodec {
	case "none":
		args = append(args, "-an")
	case "copy":
		args = append(args, "-c:a", "copy")
	default:
		args = append(args, "-c:a", cfg.acodec)
	}
	// Small clusters, flushed at once, keep the output live.
	return append(args, "-f", "matroska", "-cluster_time_limit", "200", "-flush_packets", "1", "pipe:1")
}

func run(ctx context.Context, in, out string, cfg config) error {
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
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mkv.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", ffmpegArgs(cfg)...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	// Feed ffmpeg in the background; closing stdin ends its input.
	feedErr := make(chan error, 1)
	go func() {
		defer stdin.Close()
		feedErr <- feed(ctx, src, idx, keep, mkv.NewMuxer(stdin)) // live Matroska: a pipe cannot seek
	}()
	stop := context.AfterFunc(ctx, func() { src.Close() })
	defer stop()

	// Read ffmpeg's output and write it out.
	outErr := drain(mkv.NewDemuxer(stdout), out)
	if outErr != nil {
		cancel() // stop the feeder and ffmpeg
	}
	ferr := <-feedErr
	werr := cmd.Wait()
	if outErr != nil {
		return outErr
	}
	if ctx.Err() == nil && ferr != nil {
		return ferr
	}
	if werr != nil && ctx.Err() == nil {
		return fmt.Errorf("ffmpeg: %w", werr)
	}
	return nil
}

func feed(ctx context.Context, src av.Demuxer, idx []int8, keep []av.CodecData, m *mkv.Muxer) error {
	if err := m.WriteHeader(keep); err != nil {
		return err
	}
	started := false
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF || ctx.Err() != nil {
			return m.WriteTrailer()
		}
		if err != nil {
			return err
		}
		if idx[pkt.Idx] < 0 || !started && !pkt.IsKeyFrame && keep[idx[pkt.Idx]].Type().IsVideo() {
			continue
		}
		started = true
		pkt.Idx = idx[pkt.Idx]
		if err := m.WritePacket(pkt); err != nil {
			return err // ffmpeg went away
		}
	}
}

func drain(d *mkv.Demuxer, out string) error {
	codecs, err := d.Streams()
	if err != nil {
		return fmt.Errorf("ffmpeg output: %w", err)
	}
	for i, c := range codecs {
		log.Printf("output track %d: %v", i, c.Type())
	}
	dst, err := avutil.Create(out)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.WriteHeader(codecs); err != nil {
		return err
	}
	start := time.Now()
	n := 0
	for {
		pkt, err := d.ReadPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if err := dst.WritePacket(pkt); err != nil {
			return err
		}
		n++
	}
	log.Printf("wrote %d packets in %v", n, time.Since(start).Round(time.Millisecond))
	return errors.Join(dst.WriteTrailer(), dst.Close())
}
