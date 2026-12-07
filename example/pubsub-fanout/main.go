// Command pubsub-fanout shows av/pubsub, the one-writer, many-readers queue
// that sits between a camera and everything that uses it. One source is
// read once and three consumers read the queue, each at its own pace:
//
//   - a recorder that writes a file from the cached key frame (Oldest),
//   - a statistics printer that joins live at the next key frame (Latest),
//   - a deliberately slow consumer that falls behind: the queue makes it
//     skip to the newest key frame instead of blocking the others.
//
// The source is any avutil URL or file; -re paces a file in real time.
//
//	go run ./example/pubsub-fanout -d 10s -o copy.mkv rtsp://192.168.1.10/stream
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
	"sync"
	"syscall"
	"time"

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format"
)

func main() {
	dur := flag.Duration("d", 10*time.Second, "run this long")
	out := flag.String("o", "fanout.mkv", "file the recorder writes")
	re := flag.Bool("re", false, "read the input at its own speed (for files)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: pubsub-fanout [-d 10s] [-o fanout.mkv] [-re] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *dur)
	defer cancel()
	res, err := run(ctx, flag.Arg(0), *out, *re)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("source %d packets; recorder %d; stats %d; slow %d (skipped ahead %d times)\n",
		res.source, res.recorded, res.stats, res.slow, res.skips)
}

type result struct {
	source, recorded, stats, slow, skips int
}

func run(ctx context.Context, input, out string, realtime bool) (result, error) {
	var res result
	format.RegisterAll()
	src, err := avutil.Open(input)
	if err != nil {
		return res, err
	}
	defer src.Close()
	defer context.AfterFunc(ctx, func() { src.Close() })()
	codecs, err := src.Streams()
	if err != nil {
		return res, err
	}

	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(2) // the buffer: two GOPs
	queue.WriteHeader(codecs)

	var wg sync.WaitGroup
	consume := func(name string, cursor *pubsub.QueueCursor, f func(*pubsub.QueueCursor) (int, error)) *int {
		n := new(int)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cursor.Close()
			var err error
			if *n, err = f(cursor); err != nil {
				log.Printf("%s: %v", name, err)
			}
		}()
		return n
	}
	recorded := consume("recorder", queue.Oldest(), func(c *pubsub.QueueCursor) (int, error) {
		return record(c, out)
	})
	stats := consume("stats", queue.Latest(), func(c *pubsub.QueueCursor) (int, error) {
		n := 0
		for {
			pkt, err := c.ReadPacket()
			if err != nil {
				return n, nil
			}
			n++
			if pkt.IsKeyFrame {
				log.Printf("stats: key frame at %v, %d packets so far", pkt.Time.Round(time.Millisecond), n)
			}
		}
	})
	slowCursor := queue.Latest()
	slow := consume("slow", slowCursor, func(c *pubsub.QueueCursor) (int, error) {
		n := 0
		var last time.Duration
		for {
			pkt, err := c.ReadPacket()
			if err != nil {
				return n, nil
			}
			n++
			if int(pkt.Idx) == 0 && pkt.Time-last > time.Second && last > 0 {
				res.skips++ // jumped over packets it was too slow for
			}
			if int(pkt.Idx) == 0 {
				last = pkt.Time
			}
			time.Sleep(100 * time.Millisecond) // 10 packets a second: too slow
		}
	})

	// The only reader of the source.
	start := time.Now()
	var t0 time.Duration
	var readErr error
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				readErr = err
			}
			break
		}
		if realtime {
			if res.source == 0 {
				t0 = pkt.Time
			}
			select {
			case <-time.After(time.Until(start.Add(pkt.Time - t0))):
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
		}
		queue.WritePacket(pkt)
		res.source++
	}
	queue.Close()      // consumers read what is buffered, then get io.EOF
	slowCursor.Close() // except the slow one: stop it now (Close is safe from any goroutine)
	wg.Wait()
	res.recorded, res.stats, res.slow = *recorded, *stats, *slow
	return res, readErr
}

func record(c *pubsub.QueueCursor, out string) (int, error) {
	codecs, err := c.Streams()
	if err != nil {
		return 0, err
	}
	dst, err := avutil.Create(out)
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	if err := dst.WriteHeader(codecs); err != nil {
		return 0, err
	}
	n := 0
	for {
		pkt, err := c.ReadPacket()
		if err != nil {
			break
		}
		if err := dst.WritePacket(pkt); err != nil {
			return n, err
		}
		n++
	}
	return n, errors.Join(dst.WriteTrailer(), dst.Close())
}
