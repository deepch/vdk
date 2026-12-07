// Command rtmp-to-hls turns RTMP publishers into HLS streams: OBS or ffmpeg
// publishes to rtmp://host/live/NAME and browsers play
// http://host:8080/hls/live/NAME/index.m3u8. Several streams work at once;
// each one ends with its publisher. -part enables Low-Latency HLS.
//
//	go run ./example/rtmp-to-hls -rtmp :1935 -http :8080
//	ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test
//	open http://localhost:8080/?stream=live/test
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
	"strings"
	"sync"
	"syscall"

	"github.com/deepch/vdk/format/hls"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	rtmpAddr := flag.String("rtmp", ":1935", "RTMP address publishers connect to")
	httpAddr := flag.String("http", "127.0.0.1:8080", "HTTP address players connect to")
	part := flag.Duration("part", 0, "LL-HLS part length, e.g. 200ms (0: plain HLS)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-to-hls [-rtmp :1935] [-http :8080] [-part 0]")
		flag.PrintDefaults()
	}
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s := newServer(hls.Options{PartDuration: *part})
	go func() {
		srv := &rtmp.Server{Addr: *rtmpAddr, HandlePublish: s.publish}
		log.Fatal(srv.ListenAndServe())
	}()
	ln, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("publish to rtmp://%s/live/NAME, watch http://%s/?stream=live/NAME", *rtmpAddr, ln.Addr())
	hs := &http.Server{Handler: s}
	go hs.Serve(ln)
	<-ctx.Done()
	hs.Close()
}

type server struct {
	opts    hls.Options
	mu      sync.Mutex
	streams map[string]*hls.Muxer // "live/test" -> muxer
}

func newServer(opts hls.Options) *server {
	return &server{opts: opts, streams: map[string]*hls.Muxer{}}
}

func (s *server) publish(conn *rtmp.Conn) {
	defer conn.Close()
	name := strings.Trim(conn.URL.Path, "/")
	codecs, err := conn.Streams()
	if err != nil {
		log.Printf("%s: %v", name, err)
		return
	}
	m, err := hls.NewMuxer(codecs, s.opts)
	if err != nil {
		log.Printf("%s: %v", name, err) // e.g. audio only
		return
	}
	s.mu.Lock()
	if s.streams[name] != nil {
		s.mu.Unlock()
		log.Printf("%s: already publishing, rejected", name)
		return
	}
	s.streams[name] = m
	s.mu.Unlock()
	log.Printf("%s: publishing %s", name, m.Codecs())
	defer func() {
		s.mu.Lock()
		delete(s.streams, name)
		s.mu.Unlock()
		m.Close()
		log.Printf("%s: ended", name)
	}()
	for {
		pkt, err := conn.ReadPacket()
		if err != nil {
			return
		}
		if err := m.WritePacket(pkt); err != nil {
			return
		}
	}
}

// ServeHTTP serves the player page and /hls/{stream}/{file}.
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		io.WriteString(w, page)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/hls/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// The stream name is everything before the HLS file name; HLS files
	// are index.m3u8, init.mp4, seg/N.m4s and part/N.M.m4s.
	name, file := rest, ""
	for _, marker := range []string{"/seg/", "/part/"} {
		if i := strings.LastIndex(rest, marker); i >= 0 {
			name, file = rest[:i], rest[i:]
		}
	}
	if file == "" {
		i := strings.LastIndex(rest, "/")
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		name, file = rest[:i], rest[i:]
	}
	s.mu.Lock()
	m := s.streams[name]
	s.mu.Unlock()
	if m == nil {
		http.NotFound(w, r)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = file
	w.Header().Set("Access-Control-Allow-Origin", "*")
	m.ServeHTTP(w, r2)
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtmp-to-hls</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script src="https://cdn.jsdelivr.net/npm/hls.js@1.5.20/dist/hls.min.js"></script>
<script>
const stream = new URLSearchParams(location.search).get('stream') || 'live/test';
const src = '/hls/' + stream + '/index.m3u8';
const v = document.getElementById('v');
if (v.canPlayType('application/vnd.apple.mpegurl')) {
  v.src = src;
} else {
  const h = new Hls({ lowLatencyMode: true });
  h.loadSource(src);
  h.attachMedia(v);
}
</script>
`
