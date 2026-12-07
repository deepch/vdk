//go:build ffmpeg

// Command ffmpeg-decode-jpeg decodes video in-process with the cgo FFmpeg
// bindings (cgo/ffmpeg) and saves pictures as JPEG with the Go standard
// library: one picture every -every of stream time, starting at a key
// frame, up to -n pictures. The decoded image.YCbCr can also go to any Go
// image processing (motion detection, thumbnails, overlays).
//
// It needs cgo, the FFmpeg development libraries that cgo/ffmpeg targets
// (they include libavresample, which FFmpeg removed in version 5) and the
// ffmpeg build tag:
//
//	go run -tags ffmpeg ./example/ffmpeg-decode-jpeg -every 10s -n 6 -o thumb-%02d.jpg clip.mp4
//
// Without those libraries, rtsp-snapshot decodes through the ffmpeg command
// line.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image/jpeg"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/cgo/ffmpeg"
	"github.com/deepch/vdk/format"
)

func main() {
	every := flag.Duration("every", 10*time.Second, "save a picture this often")
	n := flag.Int("n", 1, "number of pictures")
	pattern := flag.String("o", "frame-%03d.jpg", "output name pattern with one %d")
	quality := flag.Int("q", 85, "JPEG quality 1-100")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: ffmpeg-decode-jpeg [-every 10s] [-n 1] [-o frame-%03d.jpg] [-q 85] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *pattern, *every, *n, *quality); err != nil {
		log.Fatal(err)
	}
}

func run(in, pattern string, every time.Duration, n, quality int) error {
	format.RegisterAll()
	ffmpeg.SetLogLevel(ffmpeg.ERROR)
	src, err := avutil.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()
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
	if video < 0 {
		return errors.New("no video track")
	}
	dec, err := ffmpeg.NewVideoDecoder(streams[video])
	if err != nil {
		return err
	}

	saved := 0
	var next time.Duration
	decoding := false // from the key frame of the next picture on
	for saved < n {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if int(pkt.Idx) != video {
			continue
		}
		if !decoding {
			if !pkt.IsKeyFrame || pkt.Time < next {
				continue // skip whole GOPs without decoding them
			}
			decoding = true
		}
		frame, err := dec.Decode(pkt.Data)
		if err != nil {
			return err
		}
		if frame == nil {
			continue // the decoder needs more packets
		}
		name := fmt.Sprintf(pattern, saved+1)
		f, err := os.Create(name)
		if err != nil {
			frame.Free()
			return err
		}
		err = jpeg.Encode(f, &frame.Image, &jpeg.Options{Quality: quality})
		frame.Free()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		log.Printf("%s at %v", name, pkt.Time.Round(time.Millisecond))
		saved++
		next, decoding = pkt.Time+every, false
	}
	if saved == 0 {
		return errors.New("no picture decoded")
	}
	return nil
}
