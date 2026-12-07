// Command dvrip-info logs in to a DVR-IP (Xiongmai, NetSurveillance,
// "Sofia") camera or recorder, prints the tracks of its live stream and
// statistics of the first packets.
//
//	go run ./example/dvrip-info dvrip://admin:password@192.168.1.10:34567/Main
//
// The URL is dvrip://user:password@host[:port]/stream[?channel=N]; the
// stream is Main or Extra1, the channel selects a camera of a recorder.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/dvrip"
)

func main() {
	n := flag.Int("n", 250, "packets to read")
	noAudio := flag.Bool("noaudio", false, "do not demux audio")
	syncTime := flag.Bool("synctime", false, "set the device clock to the local time")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: dvrip-info [-n packets] [-noaudio] [-synctime] dvrip://user:pass@host/Main")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	opts := dvrip.Options{DisableAudio: *noAudio, SyncTime: *syncTime}
	if err := run(os.Stdout, flag.Arg(0), *n, opts); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, url string, n int, opts dvrip.Options) error {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := dvrip.DialContext(ctx, url, opts) // connect, log in, claim, start
	if err != nil {
		return err
	}
	defer c.Close()
	streams, err := c.Streams() // reads until the first key frame
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "ready in %v\n", time.Since(start).Round(time.Millisecond))
	for i, s := range streams {
		switch s := s.(type) {
		case av.VideoCodecData:
			fmt.Fprintf(w, "track %d: %v %dx%d\n", i, s.Type(), s.Width(), s.Height())
		case av.AudioCodecData:
			fmt.Fprintf(w, "track %d: %v %d Hz, %d ch\n", i, s.Type(), s.SampleRate(), s.ChannelLayout().Count())
		}
	}

	type stat struct {
		packets, keys, bytes int
		first, last          time.Duration
	}
	stats := make([]stat, len(streams))
	for i := 0; i < n; i++ {
		pkt, err := c.ReadPacket()
		if err == dvrip.ErrCodecDataChange {
			fmt.Fprintln(w, "codec data changed")
			continue
		}
		if err != nil {
			return err
		}
		s := &stats[pkt.Idx]
		if s.packets == 0 {
			s.first = pkt.Time
		}
		s.packets++
		s.bytes += len(pkt.Data)
		s.last = pkt.Time
		if pkt.IsKeyFrame {
			s.keys++
		}
	}
	for i, s := range stats {
		line := fmt.Sprintf("track %d: %d packets", i, s.packets)
		if span := (s.last - s.first).Seconds(); s.packets > 1 && span > 0 {
			line += fmt.Sprintf(", %.1f/s, %.0f kbit/s", float64(s.packets-1)/span, float64(s.bytes)*8/span/1000)
		}
		if s.keys > 0 {
			line += fmt.Sprintf(", %d key frames (GOP ~%d)", s.keys, s.packets/s.keys)
		}
		fmt.Fprintln(w, line)
	}
	return nil
}
