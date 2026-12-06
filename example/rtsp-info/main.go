// Command rtsp-info prints the tracks of an RTSP stream and statistics of
// its first packets: frame rate, GOP length and bitrate.
//
//	go run ./example/rtsp-info rtsp://user:pass@192.168.1.10/stream
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	n := flag.Int("n", 250, "packets to read")
	udp := flag.Bool("udp", false, "ask for RTP over UDP")
	timeout := flag.Duration("timeout", 10*time.Second, "RTSP read timeout")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-info [-n packets] [-udp] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *n, *udp, *timeout); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, url string, n int, udp bool, timeout time.Duration) error {
	start := time.Now()
	c, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.RtspTimeout = timeout
	c.TransportUDP = udp

	streams, err := c.Streams() // DESCRIBE, SETUP, PLAY, wait for SPS/PPS
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "ready in %v\n", time.Since(start).Round(100*time.Microsecond))
	for i, s := range streams {
		switch s := s.(type) {
		case av.VideoCodecData:
			fmt.Fprintf(w, "track %d: %v %dx%d\n", i, s.Type(), s.Width(), s.Height())
		case av.AudioCodecData:
			fmt.Fprintf(w, "track %d: %v %d Hz, %d ch\n", i, s.Type(), s.SampleRate(), s.ChannelLayout().Count())
		default:
			fmt.Fprintf(w, "track %d: %v\n", i, s.Type())
		}
	}

	type stat struct {
		packets, keys, bytes int
		first, last          time.Duration
	}
	stats := make([]stat, len(streams))
	for i := 0; i < n; i++ {
		pkt, err := c.ReadPacket()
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
		span := (s.last - s.first).Seconds()
		if s.packets < 2 || span <= 0 {
			continue
		}
		line := fmt.Sprintf("track %d: %d packets, %.1f/s, %.0f kbit/s", i, s.packets,
			float64(s.packets-1)/span, float64(s.bytes)*8/span/1000)
		if s.keys > 0 {
			line += fmt.Sprintf(", %d key frames (GOP ~%d)", s.keys, s.packets/s.keys)
		}
		fmt.Fprintln(w, line)
	}
	return nil
}
