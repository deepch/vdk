// Command rtsp-to-hls serves an RTSP camera as live HLS with fMP4 (CMAF)
// segments, playable in Safari, iOS and, with hls.js, every browser.
// With -part it becomes Low-Latency HLS: partial segments and blocking
// playlist reloads bring the delay down to about a second.
//
//	go run ./example/rtsp-to-hls -listen :8080 rtsp://192.168.1.10/stream
//	go run ./example/rtsp-to-hls -part 200ms rtsp://192.168.1.10/stream
//
// Open http://localhost:8080 or play http://localhost:8080/hls/index.m3u8.
// format/hls takes H.264 or H.265 video and AAC or Opus audio; other audio
// (G.711) is dropped.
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
	"syscall"
	"time"

	"github.com/deepch/vdk/format/hls"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	segment := flag.Duration("segment", 2*time.Second, "minimum segment length; segments end at key frames")
	part := flag.Duration("part", 0, "LL-HLS part length, e.g. 200ms (0: plain HLS)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-hls [-listen :8080] [-segment 2s] [-part 0] rtsp://...")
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
	log.Printf("open http://%s or play http://%s/hls/index.m3u8", ln.Addr(), ln.Addr())
	opts := hls.Options{SegmentDuration: *segment, PartDuration: *part}
	if err := run(ctx, flag.Arg(0), ln, opts); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, url string, ln net.Listener, opts hls.Options) error {
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	defer context.AfterFunc(ctx, func() { src.Close() })()
	codecs, err := src.Streams()
	if err != nil {
		return err
	}
	// The muxer skips tracks it cannot carry and keeps the source indexes.
	m, err := hls.NewMuxer(codecs, opts)
	if err != nil {
		return err
	}
	defer m.Close()
	log.Printf("codecs: %s", m.Codecs())

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	mux.Handle("/hls/", http.StripPrefix("/hls/", m))
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if err := m.WritePacket(pkt); err != nil {
			return err
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtsp-to-hls</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script src="https://cdn.jsdelivr.net/npm/hls.js@1.5.20/dist/hls.min.js"></script>
<script>
const v = document.getElementById('v');
if (v.canPlayType('application/vnd.apple.mpegurl')) {
  v.src = '/hls/index.m3u8'; // Safari plays HLS natively
} else {
  const h = new Hls({ lowLatencyMode: true });
  h.loadSource('/hls/index.m3u8');
  h.attachMedia(v);
}
</script>
`
