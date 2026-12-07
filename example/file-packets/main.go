// Command file-packets prints every packet of a media file, one line each,
// like ffprobe -show_packets: track, key frame flag, decode and
// presentation time, duration, size and the first bytes.
//
//	go run ./example/file-packets -n 20 clip.ts
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
)

func main() {
	n := flag.Int("n", 0, "stop after this many packets (0: all)")
	track := flag.Int("track", -1, "print only this track (-1: all)")
	head := flag.Int("bytes", 8, "how many leading data bytes to print")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-packets [-n packets] [-track i] [-bytes n] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *n, *track, *head); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, input string, limit, track, head int) error {
	format.RegisterAll()
	src, err := avutil.Open(input)
	if err != nil {
		return err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%-5s %-5s %-3s %12s %12s %10s %8s  %s\n", "#", "track", "key", "dts", "pts", "dur", "size", "data")
	for i := 0; limit == 0 || i < limit; {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if track >= 0 && int(pkt.Idx) != track {
			continue
		}
		kind := "?"
		if int(pkt.Idx) < len(streams) {
			kind = streams[pkt.Idx].Type().String()
		}
		key := ""
		if pkt.IsKeyFrame {
			key = "K"
		}
		fmt.Fprintf(w, "%-5d %-5s %-3s %12s %12s %10s %8d  % x\n", i,
			fmt.Sprintf("%d:%s", pkt.Idx, kind), key,
			ms(pkt.Time), ms(pkt.Time+pkt.CompositionTime), ms(pkt.Duration),
			len(pkt.Data), pkt.Data[:min(head, len(pkt.Data))])
		i++
	}
	return nil
}

func ms(d time.Duration) string {
	return fmt.Sprintf("%.3f", d.Seconds())
}
