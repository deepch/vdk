//go:build ffmpeg

// Command ffmpeg-audio-transcode converts audio in-process with the cgo
// FFmpeg bindings (cgo/ffmpeg) and av/transcode, while video is copied:
// e.g. the G.711 track of a camera becomes AAC so that browsers (MSE, HLS,
// flv.js) and services such as YouTube play the sound. transcode.Demuxer wraps the source and does the work inside
// ReadPacket.
//
// It needs cgo, the FFmpeg development libraries that cgo/ffmpeg targets
// (they include libavresample, which FFmpeg removed in version 5) and the
// ffmpeg build tag:
//
//	go run -tags ffmpeg ./example/ffmpeg-audio-transcode camera.mkv camera.mp4
//	go run -tags ffmpeg ./example/ffmpeg-audio-transcode rtsp://cam/stream rtmp://localhost/live/cam
//
// Without those libraries, ffmpeg-transcode does the same through the
// ffmpeg command line.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/transcode"
	"github.com/deepch/vdk/cgo/ffmpeg"
	"github.com/deepch/vdk/format"
)

func main() {
	bitrate := flag.Int("ab", 64000, "AAC bitrate in bit/s")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: ffmpeg-audio-transcode [-ab 64000] input output")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), flag.Arg(1), *bitrate); err != nil {
		log.Fatal(err)
	}
}

func run(in, out string, bitrate int) error {
	format.RegisterAll()
	ffmpeg.SetLogLevel(ffmpeg.ERROR)
	src, err := avutil.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()

	// Every audio track that is not AAC is decoded and encoded to AAC.
	tr := &transcode.Demuxer{
		Demuxer: src,
		Options: transcode.Options{
			FindAudioDecoderEncoder: func(codec av.AudioCodecData, i int) (bool, av.AudioDecoder, av.AudioEncoder, error) {
				if codec.Type() == av.AAC {
					return false, nil, nil, nil // copy
				}
				dec, err := ffmpeg.NewAudioDecoder(codec)
				if err != nil {
					return true, nil, nil, err
				}
				enc, err := ffmpeg.NewAudioEncoderByCodecType(av.AAC)
				if err != nil {
					return true, nil, nil, err
				}
				enc.SetSampleRate(codec.SampleRate())
				enc.SetChannelLayout(codec.ChannelLayout())
				enc.SetBitrate(bitrate)
				log.Printf("track %d: %v -> AAC", i, codec.Type())
				return true, dec, enc, nil
			},
		},
	}
	defer tr.Close()

	dst, err := avutil.Create(out)
	if err != nil {
		return err
	}
	defer dst.Close()
	// Streams returns the transcoded codecs; packets come out converted.
	if err := avutil.CopyFile(dst, tr); err != nil {
		return err
	}
	return dst.Close()
}
