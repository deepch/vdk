// Command rtsp-to-mse plays an RTSP camera in the browser through Media
// Source Extensions: fragmented MP4 over a WebSocket. The first message is
// the codecs string for MediaSource.isTypeSupported, then the init segment,
// then one fragment per frame. It works in every browser with MSE (iOS
// Safari 17.1+ via ManagedMediaSource) and keeps AAC audio, which WebRTC
// cannot carry.
//
//	go run ./example/rtsp-to-mse -listen :8080 rtsp://192.168.1.10/stream
//
// Then open http://localhost:8080 (the stream is at ws://localhost:8080/ws).
package main

import (
	"context"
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
	"github.com/deepch/vdk/format/mse"
	"github.com/deepch/vdk/format/rtsp"
)

// mseCodecs are the codecs format/mse (fragmented MP4) writes.
var mseCodecs = []av.CodecType{av.H264, av.H265, av.AAC}

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-mse [-listen :8080] rtsp://...")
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
	log.Printf("open http://%s", ln.Addr())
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
	idx := make([]int8, len(streams))
	var codecs []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mseCodecs, s.Type()) {
			idx[i] = int8(len(codecs))
			codecs = append(codecs, s)
		} else {
			log.Printf("track %d: %v is not supported by MSE, dropped", i, s.Type())
		}
	}

	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1)
	queue.WriteHeader(codecs)
	srcErr := make(chan error, 1)
	go func() {
		defer queue.Close()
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
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		m, err := mse.NewMuxer(r, w) // upgrades to a WebSocket
		if err != nil {
			return
		}
		defer m.WriteTrailer() // closes the socket
		cursor := queue.Oldest()
		defer cursor.Close()
		stop := context.AfterFunc(ctx, func() { cursor.Close() })
		defer stop()
		if err := m.WriteHeader(codecs); err != nil { // codecs string, init segment
			return
		}
		for {
			pkt, err := cursor.ReadPacket()
			if err != nil {
				return
			}
			if err := m.WritePacket(pkt); err != nil {
				return // the browser went away
			}
		}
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

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtsp-to-mse</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script>
const v = document.getElementById('v');
const MS = window.ManagedMediaSource || window.MediaSource;
const ms = new MS();
v.disableRemotePlayback = true;
v.src = URL.createObjectURL(ms);
ms.addEventListener('sourceopen', () => {
  const ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws');
  ws.binaryType = 'arraybuffer';
  let sb, queue = [];
  const next = () => {
    if (sb && !sb.updating && queue.length) sb.appendBuffer(queue.shift());
  };
  ws.onmessage = (e) => {
    if (typeof e.data === 'string') { // first message: the codecs
      sb = ms.addSourceBuffer('video/mp4; codecs="' + e.data + '"');
      sb.mode = 'segments';
      sb.addEventListener('updateend', () => {
        // Stay close to live: jump ahead when more than 2 s are buffered.
        const b = sb.buffered;
        if (b.length && b.end(b.length - 1) - v.currentTime > 2) v.currentTime = b.end(b.length - 1) - 0.3;
        next();
      });
      return;
    }
    queue.push(e.data);
    next();
  };
});
</script>
`
