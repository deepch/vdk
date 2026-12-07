// Command rtsp-to-http-flv serves an RTSP camera as HTTP-FLV: one long HTTP
// response per viewer carrying FLV tags as they arrive. flv.js and mpegts.js
// play it in a browser with about a second of latency; VLC, ffplay and OBS
// open the URL directly. G.711 camera audio is dropped unless -g711 is
// given: ffplay and VLC play it, but flv.js stops on it.
//
// One RTSP session feeds a pubsub queue that keeps the newest GOP, so every
// viewer starts at a key frame without waiting.
//
//	go run ./example/rtsp-to-http-flv -listen :8080 rtsp://192.168.1.10/stream
//	ffplay http://localhost:8080/live.flv      # or open http://localhost:8080
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/flv"
	"github.com/deepch/vdk/format/rtsp"
)

var g711 = flag.Bool("g711", false, "keep G.711 audio (ffplay, VLC; not flv.js)")

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-http-flv [-listen :8080] [-g711] rtsp://...")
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
	log.Printf("open http://%s or play http://%s/live.flv", ln.Addr(), ln.Addr())
	if err := run(ctx, flag.Arg(0), ln); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, url string, ln net.Listener) error {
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
	// FLV carries H.264, H.265 (Enhanced RTMP), AAC and G.711.
	idx := make([]int8, len(streams))
	var codecs []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		switch t := s.Type(); {
		case (t == av.PCM_ALAW || t == av.PCM_MULAW) && !*g711:
			log.Printf("track %d: %v dropped, browser players do not play it (use -g711 to keep it)", i, t)
		case slices.Contains(flv.CodecTypes, t):
			idx[i] = int8(len(codecs))
			codecs = append(codecs, s)
		default:
			log.Printf("track %d: %v is not supported in FLV, dropped", i, t)
		}
	}

	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1)
	queue.WriteHeader(codecs)
	srcErr := make(chan error, 1)
	go func() {
		defer queue.Close() // ends every viewer
		for {
			pkt, err := src.ReadPacket()
			if err != nil {
				srcErr <- err
				return
			}
			if idx[pkt.Idx] >= 0 {
				pkt.Idx = idx[pkt.Idx]
				queue.WritePacket(pkt)
			}
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	mux.HandleFunc("GET /live.flv", func(w http.ResponseWriter, r *http.Request) {
		serveFLV(w, r, queue)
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

// flushWriter is an http.ResponseWriter for flv.NewMuxerWriteFlusher, which
// writes without its own buffer.
type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(b []byte) (int, error) { return f.w.Write(b) }
func (f flushWriter) Flush() error                { return http.NewResponseController(f.w).Flush() }

func serveFLV(w http.ResponseWriter, r *http.Request, queue *pubsub.Queue) {
	cursor := queue.Oldest() // the cached GOP: a picture at once
	defer cursor.Close()
	stop := context.AfterFunc(r.Context(), func() { cursor.Close() })
	defer stop()
	codecs, err := cursor.Streams()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "video/x-flv")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	out := flushWriter{w}
	m := flv.NewMuxerWriteFlusher(out)
	if err := m.WriteHeader(codecs); err != nil {
		return
	}
	var t0 time.Duration
	first := true
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Print(err)
			}
			return
		}
		// Every viewer's timeline starts at 0.
		if first {
			t0, first = pkt.Time, false
		}
		if pkt.Time -= t0; pkt.Time < 0 {
			continue
		}
		if err := m.WritePacket(pkt); err != nil {
			return // the viewer went away
		}
		if out.Flush() != nil {
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtsp-to-http-flv</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script src="https://cdn.jsdelivr.net/npm/mpegts.js@1.7.3/dist/mpegts.js"></script>
<script>
const p = mpegts.createPlayer({ type: 'flv', isLive: true, url: '/live.flv' }, { enableStashBuffer: false });
p.attachMediaElement(document.getElementById('v'));
p.load();
p.play();
</script>
`
