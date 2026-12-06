// Command pktque-filters runs packets through the filters of av/pktque,
// wrapped around a demuxer with pktque.FilterDemuxer, and prints each
// packet's time before and after:
//
//   - WaitKeyFrame drops everything before the first video key frame,
//
//   - FixTime makes time start at zero and stay monotonic,
//
//   - CalcDuration fills in Duration from the gap to the previous packet,
//
//   - Walltime delivers packets at their own pace (like ffmpeg -re),
//
//   - dropAudio is a custom filter: any type with ModifyPacket is one.
//
//     go run ./example/pktque-filters -n 20 -wait -zero -dur clip.ts
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pktque"
	"github.com/deepch/vdk/format"
)

type config struct {
	n                                int
	wait, zero, dur, realtime, noAud bool
}

func main() {
	var cfg config
	flag.IntVar(&cfg.n, "n", 20, "packets to print")
	flag.BoolVar(&cfg.wait, "wait", true, "WaitKeyFrame: start at the first video key frame")
	flag.BoolVar(&cfg.zero, "zero", true, "FixTime: start time at 0 and keep it increasing")
	flag.BoolVar(&cfg.dur, "dur", true, "CalcDuration: fill in packet durations")
	flag.BoolVar(&cfg.realtime, "re", false, "Walltime: deliver packets in real time")
	flag.BoolVar(&cfg.noAud, "an", false, "custom filter: drop audio")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: pktque-filters [-n 20] [-wait] [-zero] [-dur] [-re] [-an] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), cfg); err != nil {
		log.Fatal(err)
	}
}

// dropAudio is a custom filter.
type dropAudio struct{}

func (dropAudio) ModifyPacket(pkt *av.Packet, streams []av.CodecData, videoidx, audioidx int) (drop bool, err error) {
	return streams[pkt.Idx].Type().IsAudio(), nil
}

// firstSeen is the first filter: it records the time each packet came in
// with, before the others change it.
type firstSeen struct{ times []time.Duration }

func (f *firstSeen) ModifyPacket(pkt *av.Packet, _ []av.CodecData, _, _ int) (bool, error) {
	f.times = append(f.times, pkt.Time)
	return false, nil
}

func run(w io.Writer, input string, cfg config) error {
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

	seen := &firstSeen{}
	filters := pktque.Filters{seen}
	if cfg.noAud {
		filters = append(filters, dropAudio{})
	}
	if cfg.wait {
		filters = append(filters, &pktque.WaitKeyFrame{})
	}
	if cfg.zero {
		filters = append(filters, &pktque.FixTime{StartFromZero: true, MakeIncrement: true})
	}
	if cfg.dur {
		filters = append(filters, &pktque.CalcDuration{LastTime: map[int8]time.Duration{}})
	}
	if cfg.realtime {
		filters = append(filters, &pktque.Walltime{})
	}
	d := &pktque.FilterDemuxer{Demuxer: src, Filter: filters}

	fmt.Fprintf(w, "%-8s %-3s %10s %10s %10s\n", "track", "key", "in", "out", "duration")
	start := time.Now()
	printed := 0
	for ; printed < cfg.n; printed++ {
		pkt, err := d.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		key := ""
		if pkt.IsKeyFrame {
			key = "K"
		}
		in := seen.times[len(seen.times)-1]
		fmt.Fprintf(w, "%-8s %-3s %10.3f %10.3f %10.3f\n", fmt.Sprintf("%d:%v", pkt.Idx, streams[pkt.Idx].Type()), key,
			in.Seconds(), pkt.Time.Seconds(), pkt.Duration.Seconds())
	}
	fmt.Fprintf(w, "dropped %d packets, took %v\n", len(seen.times)-printed, time.Since(start).Round(time.Millisecond))
	return nil
}
