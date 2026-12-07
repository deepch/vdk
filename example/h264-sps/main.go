// Command h264-sps decodes H.264 parameter sets: profile, level,
// resolution, cropping and frame rate, the RFC 6381 codec tag (avc1.xxxxxx)
// and the AVCDecoderConfigurationRecord that MP4 and FLV store.
//
// The parameter sets come from an Annex B file (.h264), from the
// sprop-parameter-sets of an SDP, or from hex:
//
//	go run ./example/h264-sps camera.h264
//	go run ./example/h264-sps -sprop Z0LAHtkDxWhAAAADAEAAAAwDxYuS,aMuMsg==
//	go run ./example/h264-sps -sps 6742c01ed903c56840 -pps 68cb8cb2
package main

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/deepch/vdk/codec/h264parser"
)

func main() {
	sprop := flag.String("sprop", "", "sprop-parameter-sets from an SDP: base64 SPS,PPS")
	spsHex := flag.String("sps", "", "SPS in hex")
	ppsHex := flag.String("pps", "", "PPS in hex")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: h264-sps file.h264 | -sprop SPS,PPS | -sps hex -pps hex")
		flag.PrintDefaults()
	}
	flag.Parse()

	var sps, pps []byte
	var err error
	switch {
	case flag.NArg() == 1:
		sps, pps, err = fromFile(flag.Arg(0))
	case *sprop != "":
		sps, pps, err = fromSprop(*sprop)
	case *spsHex != "":
		if sps, err = hex.DecodeString(*spsHex); err == nil {
			pps, err = hex.DecodeString(*ppsHex)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
	if err := run(os.Stdout, sps, pps); err != nil {
		log.Fatal(err)
	}
}

// fromFile returns the first SPS and PPS of an Annex B stream.
func fromFile(name string) (sps, pps []byte, err error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, nil, err
	}
	nalus, typ := h264parser.SplitNALUs(b)
	if typ != h264parser.NALU_ANNEXB {
		return nil, nil, errors.New("not an Annex B stream (no start codes)")
	}
	for _, n := range nalus {
		switch n[0] & 0x1f {
		case h264parser.NALU_SPS:
			if sps == nil {
				sps = n
			}
		case h264parser.NALU_PPS:
			if pps == nil {
				pps = n
			}
		}
	}
	if sps == nil || pps == nil {
		return nil, nil, errors.New("no SPS and PPS in the stream")
	}
	return sps, pps, nil
}

func fromSprop(s string) (sps, pps []byte, err error) {
	for _, part := range strings.Split(s, ",") {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(part))
		if err != nil || len(b) == 0 {
			return nil, nil, fmt.Errorf("bad sprop %q: %v", part, err)
		}
		switch b[0] & 0x1f {
		case h264parser.NALU_SPS:
			sps = b
		case h264parser.NALU_PPS:
			pps = b
		}
	}
	if sps == nil || pps == nil {
		return nil, nil, errors.New("sprop needs an SPS and a PPS")
	}
	return sps, pps, nil
}

var profiles = map[uint]string{
	66: "Baseline", 77: "Main", 88: "Extended", 100: "High",
	110: "High 10", 122: "High 4:2:2", 244: "High 4:4:4 Predictive",
}

func run(w io.Writer, sps, pps []byte) error {
	info, err := h264parser.ParseSPS(sps)
	if err != nil {
		return fmt.Errorf("SPS: %w", err)
	}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		return err
	}
	profile := profiles[info.ProfileIdc]
	if profile == "" {
		profile = "unknown"
	}
	// sps[2] holds constraint_set0..5_flag; set1 on Baseline means
	// Constrained Baseline, the profile WebRTC requires.
	if len(sps) > 2 && info.ProfileIdc == 66 && sps[2]&0x40 != 0 {
		profile = "Constrained Baseline"
	}
	fmt.Fprintf(w, "profile:     %s (%d)\n", profile, info.ProfileIdc)
	fmt.Fprintf(w, "level:       %.1f\n", float64(info.LevelIdc)/10)
	fmt.Fprintf(w, "resolution:  %dx%d\n", info.Width, info.Height)
	fmt.Fprintf(w, "macroblocks: %dx%d\n", info.MbWidth, info.MbHeight)
	if info.CropLeft|info.CropRight|info.CropTop|info.CropBottom != 0 {
		fmt.Fprintf(w, "crop:        left %d right %d top %d bottom %d\n", info.CropLeft, info.CropRight, info.CropTop, info.CropBottom)
	}
	if info.FPS > 0 {
		fmt.Fprintf(w, "frame rate:  %d (from VUI timing)\n", info.FPS)
	} else {
		fmt.Fprintln(w, "frame rate:  not signalled")
	}
	fmt.Fprintf(w, "codec tag:   %s\n", cd.Tag())
	fmt.Fprintf(w, "sprop:       %s,%s\n", base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps))
	fmt.Fprintf(w, "avcC:        %s\n", hex.EncodeToString(cd.AVCDecoderConfRecordBytes()))
	return nil
}
