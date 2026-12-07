// Command rtmp-to-webrtc is a low-latency WebRTC relay for RTMP publishers:
// OBS or ffmpeg publishes to rtmp://host/live/NAME and browsers watch with
// well under a second of delay at http://host:8080/?stream=live/NAME.
//
// WebRTC has no AAC, so only the video of a usual RTMP stream reaches the
// browser; publish without B-frames (x264 "zerolatency" tune or OBS
// "Baseline" profile), as WebRTC sends frames in decode order.
//
//	go run ./example/rtmp-to-webrtc -rtmp :1935 -http :8080
//	ffmpeg -re -i clip.mp4 -c:v libx264 -tune zerolatency -c:a aac -f flv rtmp://localhost/live/test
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

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtmp"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	rtmpAddr := flag.String("rtmp", ":1935", "RTMP address publishers connect to")
	httpAddr := flag.String("http", "127.0.0.1:8080", "HTTP address browsers connect to")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-to-webrtc [-rtmp :1935] [-http :8080]")
		flag.PrintDefaults()
	}
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s := newServer(ctx)
	go func() {
		log.Fatal((&rtmp.Server{Addr: *rtmpAddr, HandlePublish: s.publish}).ListenAndServe())
	}()
	ln, err := net.Listen("tcp", *httpAddr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("publish to rtmp://%s/live/NAME, watch http://%s/?stream=live/NAME", *rtmpAddr, ln.Addr())
	hs := &http.Server{Handler: s.routes()}
	go hs.Serve(ln)
	<-ctx.Done()
	hs.Close()
}

type server struct {
	ctx     context.Context
	mu      sync.Mutex
	streams map[string]*pubsub.Queue
}

func newServer(ctx context.Context) *server {
	return &server{ctx: ctx, streams: map[string]*pubsub.Queue{}}
}

func (s *server) publish(conn *rtmp.Conn) {
	defer conn.Close()
	name := strings.Trim(conn.URL.Path, "/")
	codecs, err := conn.Streams()
	if err != nil {
		return
	}
	q := pubsub.NewQueue()
	q.SetMaxGopCount(1)
	q.WriteHeader(codecs)
	s.mu.Lock()
	if s.streams[name] != nil {
		s.mu.Unlock()
		log.Printf("%s: already publishing, rejected", name)
		return
	}
	s.streams[name] = q
	s.mu.Unlock()
	log.Printf("%s: publishing %v", name, codecTypes(codecs))
	defer func() {
		s.mu.Lock()
		delete(s.streams, name)
		s.mu.Unlock()
		q.Close() // disconnects the viewers
		log.Printf("%s: ended", name)
	}()
	avutil.CopyPackets(q, conn)
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	// POST /offer?stream=live/test: SDP offer in, SDP answer out.
	mux.HandleFunc("POST /offer", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		q := s.streams[r.URL.Query().Get("stream")]
		s.mu.Unlock()
		if q == nil {
			http.Error(w, "no such stream", http.StatusNotFound)
			return
		}
		cursor := q.Oldest()
		codecs, err := cursor.Streams()
		if err != nil {
			cursor.Close()
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(webrtcv4.Options{})
		answer, err := m.Answer(r.Context(), codecs, string(offer)) // AAC is skipped
		if err != nil {
			cursor.Close()
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go s.serve(m, cursor)
		w.Header().Set("Content-Type", "application/sdp")
		io.WriteString(w, answer)
	})
	return mux
}

func (s *server) serve(m *webrtcv4.Muxer, cursor *pubsub.QueueCursor) {
	defer m.Close()
	defer cursor.Close()
	select {
	case <-m.Connected():
	case <-m.Done():
		return
	case <-s.ctx.Done():
		return
	}
	go func() {
		select {
		case <-m.Done():
		case <-s.ctx.Done():
		}
		cursor.Close()
	}()
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil || m.WritePacket(pkt) != nil {
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtmp-to-webrtc</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script>
(async () => {
  const stream = new URLSearchParams(location.search).get('stream') || 'live/test';
  const pc = new RTCPeerConnection();
  pc.addTransceiver('video', { direction: 'recvonly' });
  pc.addTransceiver('audio', { direction: 'recvonly' });
  const ms = new MediaStream();
  document.getElementById('v').srcObject = ms;
  pc.ontrack = (e) => ms.addTrack(e.track);
  await pc.setLocalDescription(await pc.createOffer());
  await new Promise((ok) => {
    pc.onicegatheringstatechange = () => pc.iceGatheringState === 'complete' && ok();
    setTimeout(ok, 1000);
  });
  const res = await fetch('/offer?stream=' + encodeURIComponent(stream), { method: 'POST', body: pc.localDescription.sdp });
  if (!res.ok) { document.title = await res.text(); return; }
  await pc.setRemoteDescription({ type: 'answer', sdp: await res.text() });
})();
</script>
`

// codecTypes lists the codec names of the tracks, e.g. [H264 AAC].
func codecTypes(codecs []av.CodecData) []av.CodecType {
	types := make([]av.CodecType, len(codecs))
	for i, c := range codecs {
		types[i] = c.Type()
	}
	return types
}
