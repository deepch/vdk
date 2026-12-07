// Command rtmp-to-rtmp plays one RTMP stream and pushes it to several RTMP
// servers at once, e.g. YouTube, Twitch and a backup server. Each
// destination reads its own cursor of a shared pubsub queue: a slow or
// failing destination skips ahead or reconnects without delaying the others.
//
//	go run ./example/rtmp-to-rtmp rtmp://localhost/live/in \
//	    rtmp://a.rtmp.youtube.com/live2/KEY1 rtmp://live.twitch.tv/app/KEY2
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	retry := flag.Duration("retry", 5*time.Second, "wait before reconnecting a failed destination")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-to-rtmp [-retry 5s] rtmp://source rtmp://dest1 [rtmp://dest2 ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), flag.Args()[1:], *retry); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, from string, to []string, retry time.Duration) error {
	src, err := rtmp.DialTimeout(from, 10*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	defer context.AfterFunc(ctx, func() { src.Close() })()
	codecs, err := src.Streams()
	if err != nil {
		return err
	}
	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1)
	queue.WriteHeader(codecs)

	var wg sync.WaitGroup
	for _, dst := range to {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				err := push(queue, dst)
				if ctx.Err() != nil || err == nil {
					return // the source ended
				}
				log.Printf("%s: %v; retrying in %v", dst, err, retry)
				select {
				case <-time.After(retry):
				case <-ctx.Done():
				}
			}
		}()
	}

	var readErr error
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if ctx.Err() == nil && err != io.EOF {
				readErr = err
			}
			break
		}
		queue.WritePacket(pkt)
	}
	queue.Close() // destinations finish the buffered packets and stop
	wg.Wait()
	return readErr
}

// push sends the queue to one destination until the queue ends (nil) or the
// destination fails.
func push(queue *pubsub.Queue, url string) error {
	cursor := queue.Latest() // join live; starts at the next key frame
	defer cursor.Close()
	dst, err := rtmp.DialTimeout(url, 10*time.Second)
	if err != nil {
		return err
	}
	defer dst.Close()
	codecs, err := cursor.Streams()
	if err != nil {
		return err
	}
	if err := dst.WriteHeader(codecs); err != nil {
		return err
	}
	log.Printf("%s: publishing", url)
	var t0 time.Duration
	first := true
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil {
			return dst.WriteTrailer() // the queue is closed
		}
		if first {
			if !pkt.IsKeyFrame {
				continue
			}
			t0, first = pkt.Time, false
		}
		if pkt.Time -= t0; pkt.Time < 0 {
			continue
		}
		if err := dst.WritePacket(pkt); err != nil {
			return err
		}
	}
}
