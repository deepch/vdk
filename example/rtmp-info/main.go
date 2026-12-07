// Command rtmp-info plays an RTMP stream and prints its tracks, the
// statistics of its first packets and the bytes received.
//
//	go run ./example/rtmp-info rtmp://127.0.0.1/live/stream
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	n := flag.Int("n", 250, "packets to read")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-info [-n packets] rtmp://host/app/stream")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *n); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, url string, n int) error {
	start := time.Now()
	c, err := rtmp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	// A stalled server must not hang the program.
	c.NetConn().SetReadDeadline(time.Now().Add(30 * time.Second))

	streams, err := c.Streams() // connect, play, wait for the sequence headers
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
		packets, keys int
		first, last   time.Duration
	}
	stats := make([]stat, len(streams))
	for i := 0; i < n; i++ {
		pkt, err := c.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		s := &stats[pkt.Idx]
		if s.packets == 0 {
			s.first = pkt.Time
		}
		s.packets++
		s.last = pkt.Time
		if pkt.IsKeyFrame {
			s.keys++
		}
	}
	for i, s := range stats {
		line := fmt.Sprintf("track %d: %d packets", i, s.packets)
		if span := (s.last - s.first).Seconds(); s.packets > 1 && span > 0 {
			line += fmt.Sprintf(", %.1f/s", float64(s.packets-1)/span)
		}
		if s.keys > 0 {
			line += fmt.Sprintf(", %d key frames", s.keys)
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "received %d bytes\n", c.RxBytes())
	return nil
}
