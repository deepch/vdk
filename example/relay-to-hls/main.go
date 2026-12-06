// Command relay-to-hls serves many RTSP cameras as HLS with av/relay and
// format/hls. HLS players poll instead of holding a connection, so the HLS
// packager of a camera starts with the first playlist request and stops
// after -idle without requests; with -ondemand the camera itself is only
// connected while that packager runs.
//
//	go run ./example/relay-to-hls -listen :8080 -ondemand \
//	    gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
//
// Play http://localhost:8080/hls/gate/index.m3u8, or open
// http://localhost:8080/?cam=gate.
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
	"time"

	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/hls"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	onDemand := flag.Bool("ondemand", false, "connect a camera only while it is watched")
	idle := flag.Duration("idle", 30*time.Second, "stop packaging a camera after this long without requests")
	part := flag.Duration("part", 0, "LL-HLS part length, e.g. 200ms (0: plain HLS)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: relay-to-hls [-listen :8080] [-ondemand] [-idle 30s] [-part 0] name=rtsp://... ...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hub := relay.NewHub(ctx, relay.Options{})
	for i, arg := range flag.Args() {
		name, url, ok := strings.Cut(arg, "=")
		if !ok || strings.Contains(name, "/") {
			name, url = fmt.Sprintf("cam%d", i+1), arg
		}
		if err := hub.Add(name, relay.Config{URL: url, OnDemand: *onDemand}); err != nil {
			log.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("open http://%s/?cam=%s", ln.Addr(), hub.Names()[0])
	srv := &http.Server{Handler: newServer(ctx, hub, *idle, hls.Options{PartDuration: *part})}
	go srv.Serve(ln)
	<-ctx.Done()
	srv.Close()
	hub.Wait()
}

type server struct {
	ctx  context.Context
	hub  *relay.Hub
	idle time.Duration
	opts hls.Options

	mu   sync.Mutex
	pkgs map[string]*packager
}

// packager feeds one camera into an HLS muxer while it is requested.
type packager struct {
	ready chan struct{} // closed once m or err is set
	m     *hls.Muxer
	err   error
	mu    sync.Mutex
	last  time.Time // last request
}

func newServer(ctx context.Context, hub *relay.Hub, idle time.Duration, opts hls.Options) *server {
	return &server{ctx: ctx, hub: hub, idle: idle, opts: opts, pkgs: map[string]*packager{}}
}

// packager returns the running packager of a camera, starting it if needed.
func (s *server) packager(name string) (*packager, error) {
	st, ok := s.hub.Get(name)
	if !ok {
		return nil, relay.ErrNotFound
	}
	s.mu.Lock()
	p := s.pkgs[name]
	if p == nil {
		p = &packager{ready: make(chan struct{}), last: time.Now()}
		s.pkgs[name] = p
		go s.run(name, st, p)
	}
	s.mu.Unlock()
	p.mu.Lock()
	p.last = time.Now()
	p.mu.Unlock()
	<-p.ready
	return p, p.err
}

func (s *server) run(name string, st *relay.Stream, p *packager) {
	defer func() {
		s.mu.Lock()
		delete(s.pkgs, name)
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	codecs, err := st.Codecs(ctx) // connects an on-demand camera
	cancel()
	var v *relay.Viewer
	if err == nil {
		v = st.Subscribe()
		defer v.Close() // the last viewer gone stops an on-demand camera
		p.m, err = hls.NewMuxer(codecs, s.opts)
	}
	p.err = err
	close(p.ready)
	if err != nil {
		log.Printf("%s: %v", name, err)
		return
	}
	defer p.m.Close()
	log.Printf("%s: packaging %s", name, p.m.Codecs())

	_, gen := v.Codecs()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case pkt := <-v.Packets():
			if _, g := v.Codecs(); g != gen {
				// New codec parameters need a new init segment: end
				// this packager; the next request starts a fresh one.
				log.Printf("%s: codecs changed", name)
				return
			}
			p.m.WritePacket(pkt)
		case <-tick.C:
			p.mu.Lock()
			idle := time.Since(p.last) > s.idle
			p.mu.Unlock()
			if idle {
				log.Printf("%s: no requests, stopping", name)
				return
			}
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		io.WriteString(w, page)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/hls/")
	name, file, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 {
		http.NotFound(w, r)
		return
	}
	p, err := s.packager(name)
	if err == relay.ErrNotFound {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + file
	p.m.ServeHTTP(w, r2)
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>relay-to-hls</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script src="https://cdn.jsdelivr.net/npm/hls.js@1.5.20/dist/hls.min.js"></script>
<script>
const cam = new URLSearchParams(location.search).get('cam') || 'cam1';
const src = '/hls/' + encodeURIComponent(cam) + '/index.m3u8';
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
