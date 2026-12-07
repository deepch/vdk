// Command file-to-rtmp publishes a media file to an RTMP server in real
// time, like ffmpeg -re -i file -c copy -f flv: a test stream for a player,
// a 24/7 loop channel with -loop, or a way to feed a server without a
// camera. The file is not re-encoded; it needs H.264 or H.265 video and AAC
// audio (MP4, FLV, TS or MKV).
//
//	go run ./example/file-to-rtmp -loop clip.mp4 rtmp://localhost/live/test
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	loop := flag.Bool("loop", false, "start over at the end of the file, forever")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-to-rtmp [-loop] file rtmp://server/app/stream")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), flag.Arg(1), *loop); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, file, url string, loop bool) error {
	format.RegisterAll()
	codecs, idx, err := probe(file)
	if err != nil {
		return err
	}
	dst, err := rtmp.DialTimeout(url, 10*time.Second)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := dst.WriteHeader(codecs); err != nil {
		return err
	}
	log.Printf("publishing %s to %s", file, url)

	start := time.Now()
	var offset time.Duration // output time where this pass of the file starts
	for {
		end, err := pass(ctx, file, idx, dst, start, offset)
		if err != nil || ctx.Err() != nil || !loop {
			if ctx.Err() != nil {
				err = nil
			}
			return errors.Join(err, dst.WriteTrailer())
		}
		offset = end
	}
}

// probe returns the tracks RTMP can carry and the index map.
func probe(file string) ([]av.CodecData, []int8, error) {
	src, err := avutil.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return nil, nil, err
	}
	idx := make([]int8, len(streams))
	var codecs []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(rtmp.CodecTypes, s.Type()) {
			idx[i] = int8(len(codecs))
			codecs = append(codecs, s)
		} else {
			log.Printf("track %d: %v cannot be sent over RTMP, dropped", i, s.Type())
		}
	}
	if len(codecs) == 0 {
		return nil, nil, errors.New("no track RTMP can carry")
	}
	return codecs, idx, nil
}

// pass sends the file once, paced by the wall clock, and returns the
// output time just after its last packet.
func pass(ctx context.Context, file string, idx []int8, dst av.PacketWriter, start time.Time, offset time.Duration) (time.Duration, error) {
	src, err := avutil.Open(file)
	if err != nil {
		return offset, err
	}
	defer src.Close()
	if _, err := src.Streams(); err != nil {
		return offset, err
	}
	end := offset
	first := true
	var t0 time.Duration
	for ctx.Err() == nil {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return end, err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if first {
			t0, first = pkt.Time, false // files need not start at 0
		}
		pkt.Idx = idx[pkt.Idx]
		pkt.Time = offset + pkt.Time - t0
		// Real time: wait until the packet is due.
		select {
		case <-time.After(time.Until(start.Add(pkt.Time))):
		case <-ctx.Done():
			return end, nil
		}
		if err := dst.WritePacket(pkt); err != nil {
			return end, err
		}
		d := pkt.Duration
		if d == 0 {
			d = 40 * time.Millisecond
		}
		end = max(end, pkt.Time+d)
	}
	return end, nil
}
