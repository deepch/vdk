// Command annexb-to-mkv wraps raw elementary streams into a container: an
// H.264 or H.265 Annex B file (from an encoder, a hardware camera module or
// ffmpeg -f h264) and, optionally, an ADTS AAC file. Annex B has no
// timestamps, so frames get them from -fps; AAC frames carry their own
// sample count. The output extension picks the container (.mkv, .mp4 for
// H.264 only, .ts, .flv).
//
//	go run ./example/annexb-to-mkv -fps 30 -o out.mkv camera.h264
//	go run ./example/annexb-to-mkv -fps 25 -audio sound.aac -o out.mp4 video.h264
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format"
)

func main() {
	fps := flag.Float64("fps", 25, "video frame rate")
	audio := flag.String("audio", "", "ADTS AAC file to add")
	out := flag.String("o", "out.mkv", "output file")
	hevc := flag.Bool("hevc", false, "the input is H.265 (default: by extension .h265/.265/.hevc)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: annexb-to-mkv [-fps 25] [-audio a.aac] [-o out.mkv] video.h264")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || *fps <= 0 {
		flag.Usage()
		os.Exit(2)
	}
	ext := strings.ToLower(filepath.Ext(flag.Arg(0)))
	isHEVC := *hevc || ext == ".h265" || ext == ".265" || ext == ".hevc"
	if err := run(flag.Arg(0), *audio, *out, *fps, isHEVC); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s", *out)
}

func run(videoFile, audioFile, out string, fps float64, hevc bool) error {
	format.RegisterAll()
	raw, err := os.ReadFile(videoFile)
	if err != nil {
		return err
	}
	vcd, video, err := splitVideo(raw, hevc, time.Duration(float64(time.Second)/fps))
	if err != nil {
		return err
	}
	codecs := []av.CodecData{vcd}
	pkts := video
	if audioFile != "" {
		raw, err := os.ReadFile(audioFile)
		if err != nil {
			return err
		}
		acd, audio, err := splitADTS(raw)
		if err != nil {
			return err
		}
		codecs = append(codecs, acd)
		pkts = interleave(video, audio)
	}

	dst, err := avutil.Create(out)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.WriteHeader(codecs); err != nil {
		return err
	}
	for _, p := range pkts {
		if err := dst.WritePacket(p); err != nil {
			return err
		}
	}
	if err := dst.WriteTrailer(); err != nil {
		return err
	}
	return dst.Close()
}

// splitVideo cuts an Annex B stream into access units. A new frame starts
// at an access unit delimiter or at the first slice of a picture; the
// parameter sets go into the codec data. Frames come out in AVCC (length
// prefixed), as MP4 and Matroska store them.
func splitVideo(raw []byte, hevc bool, frame time.Duration) (av.CodecData, []av.Packet, error) {
	nalus, typ := h264parser.SplitNALUs(raw)
	if typ != h264parser.NALU_ANNEXB {
		return nil, nil, errors.New("not an Annex B stream (no start codes)")
	}
	var vps, sps, pps []byte
	var pkts []av.Packet
	var au []byte
	key, hasSlice := false, false
	flush := func() {
		if hasSlice {
			pkts = append(pkts, av.Packet{IsKeyFrame: key, Data: au, Time: time.Duration(len(pkts)) * frame, Duration: frame})
		}
		au, key, hasSlice = nil, false, false
	}
	for _, n := range nalus {
		if len(n) < 2 {
			continue
		}
		var aud, param, slice, idr, firstSlice bool
		if hevc {
			t := (n[0] >> 1) & 0x3f
			aud, param, slice = t == 35, t >= 32 && t <= 34, t < 32
			idr = t >= 16 && t <= 21
			firstSlice = slice && len(n) > 2 && n[2]&0x80 != 0 // first_slice_segment_in_pic_flag
			switch t {
			case 32:
				vps = n
			case 33:
				sps = n
			case 34:
				pps = n
			}
		} else {
			t := n[0] & 0x1f
			aud, param, slice = t == 9, t == 7 || t == 8, t == 1 || t == 5
			idr = t == 5
			firstSlice = slice && n[1]&0x80 != 0 // first_mb_in_slice == 0
			switch t {
			case 7:
				sps = n
			case 8:
				pps = n
			}
		}
		if aud || firstSlice && hasSlice {
			flush()
		}
		if param || aud {
			continue // kept in the codec data
		}
		hasSlice = hasSlice || slice
		key = key || idr
		au = append(au, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
		au = append(au, n...)
	}
	flush()
	if hevc {
		if vps == nil || sps == nil || pps == nil {
			return nil, nil, errors.New("no VPS, SPS and PPS in the stream")
		}
		cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
		return cd, pkts, err
	}
	if sps == nil || pps == nil {
		return nil, nil, errors.New("no SPS and PPS in the stream")
	}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	return cd, pkts, err
}

// splitADTS strips the ADTS headers and times the frames by sample count.
func splitADTS(raw []byte) (av.CodecData, []av.Packet, error) {
	var cd av.CodecData
	var pkts []av.Packet
	samples := 0
	for len(raw) > 0 {
		cfg, hdr, flen, n, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			return nil, nil, err
		}
		if flen > len(raw) {
			break // truncated last frame
		}
		if cd == nil {
			if cd, err = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg); err != nil {
				return nil, nil, err
			}
		}
		rate := time.Duration(cfg.SampleRate)
		pkts = append(pkts, av.Packet{Idx: 1, Data: raw[hdr:flen], Time: time.Duration(samples) * time.Second / rate, Duration: time.Duration(n) * time.Second / rate})
		samples += n
		raw = raw[flen:]
	}
	if cd == nil {
		return nil, nil, errors.New("no AAC frames")
	}
	return cd, pkts, nil
}

// interleave merges the tracks in time order, as muxers expect.
func interleave(video, audio []av.Packet) []av.Packet {
	out := make([]av.Packet, 0, len(video)+len(audio))
	for len(video) > 0 || len(audio) > 0 {
		if len(audio) > 0 && (len(video) == 0 || audio[0].Time < video[0].Time) {
			out, audio = append(out, audio[0]), audio[1:]
		} else {
			out, video = append(out, video[0]), video[1:]
		}
	}
	return out
}
