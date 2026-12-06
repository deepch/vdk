// Command rtsp-reconnect shows how to keep reading a camera for days: it
// reconnects with exponential backoff after errors, treats a silent camera
// (no packets for -stall) as an error, follows codec changes, and gives the
// consumer one continuous timeline across reconnects. It feeds a pubsub
// queue, the usual hand-off to recorders and viewers, and logs the state.
//
//	go run ./example/rtsp-reconnect -stall 5s rtsp://192.168.1.10/stream
//
// av/relay packages the same logic for many cameras; this is the
// single-camera version to copy into your own program.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtsp"
)

type config struct {
	stall      time.Duration // reconnect when no packet arrives for this long
	minBackoff time.Duration
	maxBackoff time.Duration
	logf       func(format string, args ...any)
}

func main() {
	cfg := config{logf: log.Printf}
	flag.DurationVar(&cfg.stall, "stall", 10*time.Second, "reconnect when the camera is silent this long")
	flag.DurationVar(&cfg.minBackoff, "backoff", time.Second, "first wait before reconnecting")
	flag.DurationVar(&cfg.maxBackoff, "maxbackoff", 30*time.Second, "longest wait before reconnecting")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-reconnect [-stall 10s] [-backoff 1s] [-maxbackoff 30s] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	queue := pubsub.NewQueue()
	go func() { // a consumer: one line per key frame
		c := queue.Latest()
		for {
			pkt, err := c.ReadPacket()
			if err != nil {
				return
			}
			if pkt.IsKeyFrame {
				log.Printf("key frame at %v", pkt.Time.Round(time.Millisecond))
			}
		}
	}()
	run(ctx, flag.Arg(0), cfg, queue)
}

// run reads the camera into queue until ctx is done.
func run(ctx context.Context, url string, cfg config, queue *pubsub.Queue) {
	defer queue.Close()
	backoff := cfg.minBackoff
	var offset time.Duration // continuous output time across sessions
	var codecs []av.CodecData
	for ctx.Err() == nil {
		start := time.Now()
		last, err := session(ctx, url, cfg, offset, &codecs, queue)
		offset = last + 40*time.Millisecond // the next session starts after it
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = cfg.minBackoff // it worked for a while: start over
		}
		cfg.logf("camera: %v; reconnecting in %v", err, backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		backoff = min(backoff*2, cfg.maxBackoff)
	}
}

var errStalled = errors.New("no packets")

// session runs one connection. It returns the output time of the last
// packet it wrote.
func session(ctx context.Context, url string, cfg config, offset time.Duration, codecs *[]av.CodecData, queue *pubsub.Queue) (time.Duration, error) {
	last := offset
	cfg.logf("connecting")
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return last, err
	}
	defer func() { src.Close() }()
	src.RtspTimeout = 2 * cfg.stall // the watchdog below acts first

	// The watchdog closes the connection when the camera falls silent;
	// that ends a blocked ReadPacket.
	alive := make(chan struct{}, 1)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	go func() {
		t := time.NewTimer(cfg.stall)
		defer t.Stop()
		for {
			select {
			case <-alive:
				t.Reset(cfg.stall)
			case <-t.C:
				stalled.Store(true)
				src.Close()
				return
			case <-wctx.Done():
				src.Close()
				return
			}
		}
	}()

	streams, err := src.Streams()
	if err != nil {
		return last, err
	}
	if !avutil.Equal(streams, *codecs) {
		// New codecs: cursors resume at the next key frame.
		*codecs = streams
		queue.WriteHeader(streams)
	}
	cfg.logf("connected: %d tracks", len(streams))

	var t0 time.Duration
	first := true
	for {
		pkt, err := src.ReadPacket()
		if errors.Is(err, rtsp.ErrCodecDataChange) {
			cfg.logf("codec parameters changed")
			if src, err = src.HandleCodecDataChange(); err != nil {
				return last, err
			}
			if streams, err = src.Streams(); err != nil {
				return last, err
			}
			*codecs = streams
			queue.WriteHeader(streams)
			continue
		}
		if err != nil {
			if stalled.Load() {
				return last, errStalled
			}
			return last, err
		}
		select {
		case alive <- struct{}{}:
		default:
		}
		if first {
			t0, first = pkt.Time, false
		}
		pkt.Time = offset + pkt.Time - t0
		last = max(last, pkt.Time)
		queue.WritePacket(pkt)
	}
}
