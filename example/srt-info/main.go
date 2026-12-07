// Command srt-info prints the tracks of an MPEG-TS stream over SRT and
// statistics of its first packets: frame rate, GOP length and bitrate. It
// reads the stream the way a WebRTC gateway would, from the packet queue
// and the signal channel of format/srt (the shape of format/rtspv2).
//
//	go run ./example/srt-info 'srt://127.0.0.1:9000?streamid=read:cam1'
//	go run ./example/srt-info 'srt://:9000?mode=listener'   # then publish with ffmpeg or OBS
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/srt"
)

func main() {
	n := flag.Int("n", 250, "packets to read")
	timeout := flag.Duration("timeout", 10*time.Second, "no-data timeout, and the wait for a caller in listener mode")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: srt-info [-n packets] [-timeout d] 'srt://host:port?streamid=...&passphrase=...&latency=...&mode=caller|listener'")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *n, *timeout); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, url string, n int, timeout time.Duration) error {
	start := time.Now()
	c, err := srt.Dial(srt.SRTClientOptions{
		URL:              url,
		DialTimeout:      timeout,
		ReadWriteTimeout: timeout,
	})
	if err != nil {
		return err
	}
	defer c.Close()

	fmt.Fprintf(w, "ready in %v, stream id %q\n", time.Since(start).Round(100*time.Microsecond), c.StreamID)
	streams := c.CodecData
	printStreams(w, streams)

	type stat struct {
		packets, keys, bytes int
		first, last          time.Duration
	}
	stats := make([]stat, len(streams))
read:
	for i := 0; i < n; {
		select {
		case signal := <-c.Signals:
			switch signal {
			case srt.SignalCodecUpdate:
				streams, _ = c.Streams()
				fmt.Fprintln(w, "codec data changed")
				printStreams(w, streams)
			case srt.SignalStreamRTPStop:
				fmt.Fprintln(w, "stream ended")
				break read
			}
		case pkt := <-c.OutgoingPacketQueue:
			i++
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

func printStreams(w io.Writer, streams []av.CodecData) {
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
}
