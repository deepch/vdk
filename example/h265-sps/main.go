// Command h265-sps decodes H.265 (HEVC) parameter sets: profile, level,
// resolution and frame rate, the RFC 6381 codec tag (hvc1...) that MSE and
// HLS want, and the HEVCDecoderConfigurationRecord (hvcC) of MP4 and MKV.
//
// The parameter sets come from an Annex B file (.h265, .hevc) or from the
// sprop-vps, sprop-sps and sprop-pps of an SDP:
//
//	go run ./example/h265-sps camera.h265
//	go run ./example/h265-sps -vps QAEMAf//... -sps QgEBAWAA... -pps RAHA...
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

	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

func main() {
	vps64 := flag.String("vps", "", "VPS in base64 (sprop-vps)")
	sps64 := flag.String("sps", "", "SPS in base64 (sprop-sps)")
	pps64 := flag.String("pps", "", "PPS in base64 (sprop-pps)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: h265-sps file.h265 | -vps b64 -sps b64 -pps b64")
		flag.PrintDefaults()
	}
	flag.Parse()

	var vps, sps, pps []byte
	var err error
	switch {
	case flag.NArg() == 1:
		vps, sps, pps, err = fromFile(flag.Arg(0))
	case *sps64 != "":
		vps, sps, pps, err = fromBase64(*vps64, *sps64, *pps64)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
	if err := run(os.Stdout, vps, sps, pps); err != nil {
		log.Fatal(err)
	}
}

// fromFile returns the first VPS, SPS and PPS of an Annex B stream.
func fromFile(name string) (vps, sps, pps []byte, err error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, nil, nil, err
	}
	// Start codes are the same in H.264 and H.265.
	nalus, typ := h264parser.SplitNALUs(b)
	if typ != h264parser.NALU_ANNEXB {
		return nil, nil, nil, errors.New("not an Annex B stream (no start codes)")
	}
	for _, n := range nalus {
		switch (n[0] >> 1) & 0x3f {
		case h265parser.NAL_UNIT_VPS:
			vps = first(vps, n)
		case h265parser.NAL_UNIT_SPS:
			sps = first(sps, n)
		case h265parser.NAL_UNIT_PPS:
			pps = first(pps, n)
		}
	}
	if vps == nil || sps == nil || pps == nil {
		return nil, nil, nil, errors.New("no VPS, SPS and PPS in the stream")
	}
	return vps, sps, pps, nil
}

func first(have, n []byte) []byte {
	if have != nil {
		return have
	}
	return n
}

func fromBase64(v, s, p string) (vps, sps, pps []byte, err error) {
	if vps, err = base64.StdEncoding.DecodeString(v); err != nil {
		return
	}
	if sps, err = base64.StdEncoding.DecodeString(s); err != nil {
		return
	}
	pps, err = base64.StdEncoding.DecodeString(p)
	return
}

// profileTierLevel reads general_profile_idc, the tier and
// general_level_idc from the profile_tier_level() at the start of an SPS.
func profileTierLevel(sps []byte) (profile uint, tier string, level uint, err error) {
	// Remove the emulation prevention bytes (00 00 03) first.
	b := h264parser.RemoveH264orH265EmulationBytes(sps)
	// 2 bytes NAL header, 1 byte vps id/max_sub_layers, then
	// profile_space(2) tier(1) profile_idc(5), 4 bytes compatibility
	// flags, 6 bytes constraint flags, level_idc.
	if len(b) < 15 {
		return 0, "", 0, errors.New("SPS too short")
	}
	tier = "Main"
	if b[3]&0x20 != 0 {
		tier = "High"
	}
	return uint(b[3] & 0x1f), tier, uint(b[14]), nil
}

var profiles = map[uint]string{1: "Main", 2: "Main 10", 3: "Main Still Picture", 4: "Range Extensions"}

func run(w io.Writer, vps, sps, pps []byte) error {
	info, err := h265parser.ParseSPS(sps)
	if err != nil {
		return fmt.Errorf("SPS: %w", err)
	}
	cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
	if err != nil {
		return err
	}
	profileIdc, tier, levelIdc, err := profileTierLevel(sps)
	if err != nil {
		return err
	}
	profile := profiles[profileIdc]
	if profile == "" {
		profile = "unknown"
	}
	fmt.Fprintf(w, "profile:    %s (%d)\n", profile, profileIdc)
	fmt.Fprintf(w, "tier:       %s\n", tier)
	fmt.Fprintf(w, "level:      %.1f\n", float64(levelIdc)/30)
	fmt.Fprintf(w, "resolution: %dx%d\n", info.Width, info.Height)
	if info.PicWidthInLumaSamples != info.Width || info.PicHeightInLumaSamples != info.Height {
		fmt.Fprintf(w, "coded size: %dx%d\n", info.PicWidthInLumaSamples, info.PicHeightInLumaSamples)
	}
	if fps := cd.FPS(); fps > 0 {
		fmt.Fprintf(w, "frame rate: %d (from VUI timing)\n", fps)
	} else {
		fmt.Fprintln(w, "frame rate: not signalled")
	}
	fmt.Fprintf(w, "codec tag:  %s\n", cd.Tag())
	fmt.Fprintf(w, "sprop:      sprop-vps=%s;sprop-sps=%s;sprop-pps=%s\n",
		base64.StdEncoding.EncodeToString(vps), base64.StdEncoding.EncodeToString(sps), base64.StdEncoding.EncodeToString(pps))
	fmt.Fprintf(w, "hvcC:       %s\n", hex.EncodeToString(cd.AVCDecoderConfRecordBytes()))
	return nil
}
