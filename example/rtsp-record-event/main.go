// Command rtsp-record-event keeps the last seconds of an RTSP camera in
// memory and saves a clip when an event fires, so the clip shows what
// happened before the event too (pre-roll). An event is an HTTP request,
// e.g. from a motion sensor, a door bell or a camera's own HTTP alarm:
//
//	go run ./example/rtsp-record-event -pre 5s -post 10s rtsp://192.168.1.10/stream
//	curl -X POST localhost:8080/trigger          # returns the clip name
//	curl -X POST 'localhost:8080/trigger?wait=1' # returns when it is written
//
// A trigger during a clip extends it instead of starting another one.
// Clips start at a key frame at least -pre before the trigger, when the
// buffer has one.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/mkv"
	"github.com/deepch/vdk/format/rtsp"
)

type config struct {
	dir       string
	pre, post time.Duration
}

func main() {
	var cfg config
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address for triggers")
	flag.StringVar(&cfg.dir, "dir", "events", "output directory")
	flag.DurationVar(&cfg.pre, "pre", 5*time.Second, "pre-roll: recording before the trigger")
	flag.DurationVar(&cfg.post, "post", 10*time.Second, "recording after the last trigger")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-record-event [-listen :8080] [-dir events] [-pre 5s] [-post 10s] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("trigger with: curl -X POST http://%s/trigger", ln.Addr())
	if err := run(ctx, flag.Arg(0), ln, cfg); err != nil {
		log.Fatal(err)
	}
}

// recorder writes at most one clip at a time.
type recorder struct {
	cfg    config
	queue  *pubsub.Queue
	codecs []av.CodecData

	mu     sync.Mutex
	latest time.Duration // time of the newest camera packet
	until  time.Duration // current clip ends here; 0 when idle
	name   string
	done   chan struct{} // closed when the current clip is written
}

// trigger starts a clip or extends the current one. It returns the clip
// file and a channel closed when it is complete.
func (r *recorder) trigger() (string, chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.until = r.latest + r.cfg.post
	if r.done != nil {
		return r.name, r.done // extended
	}
	r.name = filepath.Join(r.cfg.dir, "event-"+time.Now().Format("2006-01-02T15-04-05.000")+".mkv")
	r.done = make(chan struct{})
	go r.write(r.name, r.queue.DelayedTime(r.cfg.pre), r.done)
	return r.name, r.done
}

func (r *recorder) write(name string, cursor *pubsub.QueueCursor, done chan struct{}) {
	defer func() {
		r.mu.Lock()
		r.done, r.until = nil, 0
		r.mu.Unlock()
		close(done)
	}()
	defer cursor.Close()
	if err := r.writeClip(name, cursor); err != nil {
		log.Printf("%s: %v", name, err)
		return
	}
	log.Printf("saved %s", name)
}

func (r *recorder) writeClip(name string, cursor *pubsub.QueueCursor) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer f.Close()
	m := mkv.NewMuxer(f)
	if err := m.WriteHeader(r.codecs); err != nil {
		return err
	}
	started := false
	var t0 time.Duration
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil {
			break // the camera stopped: save what we have
		}
		r.mu.Lock()
		until := r.until
		r.mu.Unlock()
		if pkt.Time > until {
			break
		}
		if !started {
			if !pkt.IsKeyFrame || !r.codecs[pkt.Idx].Type().IsVideo() {
				continue
			}
			started, t0 = true, pkt.Time
		}
		if pkt.Time -= t0; pkt.Time < 0 {
			continue
		}
		if err := m.WritePacket(pkt); err != nil {
			return err
		}
	}
	if err := m.WriteTrailer(); err != nil {
		return err
	}
	return f.Close()
}

func run(ctx context.Context, url string, ln net.Listener, cfg config) error {
	if err := os.MkdirAll(cfg.dir, 0o755); err != nil {
		return err
	}
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	idx := make([]int8, len(streams))
	var codecs []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mkv.CodecTypes, s.Type()) {
			idx[i] = int8(len(codecs))
			codecs = append(codecs, s)
		}
	}

	// The queue is the pre-roll buffer: about 100 packets per second
	// (video and audio), plus room for a GOP.
	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1 << 20) // bounded by packets, not GOPs
	queue.SetMaxPackets(int(cfg.pre.Seconds()+5) * 100)
	queue.WriteHeader(codecs)
	rec := &recorder{cfg: cfg, queue: queue, codecs: codecs}

	srcErr := make(chan error, 1)
	go func() {
		defer queue.Close()
		for {
			pkt, err := src.ReadPacket()
			if err != nil {
				srcErr <- err
				return
			}
			if idx[pkt.Idx] < 0 {
				continue
			}
			pkt.Idx = idx[pkt.Idx]
			rec.mu.Lock()
			rec.latest = max(rec.latest, pkt.Time)
			rec.mu.Unlock()
			queue.WritePacket(pkt)
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /trigger", func(w http.ResponseWriter, r *http.Request) {
		name, done := rec.trigger()
		if r.URL.Query().Get("wait") != "" {
			select {
			case <-done:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintln(w, name)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	select {
	case <-ctx.Done():
		return nil
	case err := <-srcErr:
		return fmt.Errorf("camera: %w", err)
	}
}
