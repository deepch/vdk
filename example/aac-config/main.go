// Command aac-config decodes an AAC AudioSpecificConfig, as found in an SDP
// (config=1190) or an MP4 esds box, or scans an ADTS file (.aac) and prints
// its configuration, frame count and duration.
//
//	go run ./example/aac-config -config 1190
//	go run ./example/aac-config audio.aac
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/codec/aacparser"
)

func main() {
	config := flag.String("config", "", "AudioSpecificConfig in hex")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: aac-config -config hex | aac-config file.aac")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch {
	case *config != "":
		err = fromConfig(os.Stdout, *config)
	case flag.NArg() == 1:
		err = fromADTS(os.Stdout, flag.Arg(0))
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

var objectTypes = map[uint]string{
	aacparser.AOT_AAC_MAIN: "AAC Main",
	aacparser.AOT_AAC_LC:   "AAC LC",
	aacparser.AOT_AAC_SSR:  "AAC SSR",
	aacparser.AOT_AAC_LTP:  "AAC LTP",
	aacparser.AOT_SBR:      "HE-AAC (SBR)",
	aacparser.AOT_PS:       "HE-AACv2 (PS)",
}

func print(w io.Writer, cfg aacparser.MPEG4AudioConfig) error {
	cd, err := aacparser.NewCodecDataFromMPEG4AudioConfig(cfg)
	if err != nil {
		return err
	}
	name := objectTypes[cfg.ObjectType]
	if name == "" {
		name = "other"
	}
	fmt.Fprintf(w, "object type: %s (%d)\n", name, cfg.ObjectType)
	fmt.Fprintf(w, "sample rate: %d Hz (index %d)\n", cfg.SampleRate, cfg.SampleRateIndex)
	fmt.Fprintf(w, "channels:    %d (%v)\n", cfg.ChannelLayout.Count(), cfg.ChannelLayout)
	fmt.Fprintf(w, "codec tag:   %s\n", cd.Tag())
	fmt.Fprintf(w, "config:      %s\n", hex.EncodeToString(cd.MPEG4AudioConfigBytes()))
	return nil
}

func fromConfig(w io.Writer, s string) error {
	b, err := hex.DecodeString(s)
	if err != nil {
		return err
	}
	cfg, err := aacparser.ParseMPEG4AudioConfigBytes(b)
	if err != nil {
		return err
	}
	if err := print(w, cfg); err != nil {
		return err
	}
	// The 7-byte ADTS header a raw frame of 100 bytes would get.
	hdr := make([]byte, aacparser.ADTSHeaderLength)
	aacparser.FillADTSHeader(hdr, cfg, 1024, 100)
	fmt.Fprintf(w, "ADTS header: % x (for a 100-byte frame)\n", hdr)
	return nil
}

func fromADTS(w io.Writer, name string) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	var first aacparser.MPEG4AudioConfig
	frames, samples := 0, 0
	for len(b) > 0 {
		cfg, _, flen, n, err := aacparser.ParseADTSHeader(b)
		if err != nil {
			return fmt.Errorf("frame %d: %w", frames, err)
		}
		if flen > len(b) {
			return fmt.Errorf("frame %d is truncated", frames)
		}
		if frames == 0 {
			first = cfg
		}
		frames++
		samples += n
		b = b[flen:]
	}
	if frames == 0 {
		return errors.New("empty file")
	}
	if err := print(w, first); err != nil {
		return err
	}
	dur := time.Duration(samples) * time.Second / time.Duration(first.SampleRate)
	fmt.Fprintf(w, "frames:      %d\n", frames)
	fmt.Fprintf(w, "duration:    %v\n", dur.Round(time.Millisecond))
	return nil
}
