// Command rtsp-to-webrtc plays one RTSP camera in any number of browsers:
// one RTSP session, a GOP cache, and one WebRTC peer per browser tab.
//
//	go run ./example/rtsp-to-webrtc -listen :8080 rtsp://user:pass@192.168.1.10/stream
//
// Then open http://localhost:8080. RTSPtoWebRTC is the full version of
// this program, with reconnects, many cameras and on-demand streams.
// WebRTC carries H.264, H.265 (where the browser supports it), Opus and
// 8 kHz G.711; AAC audio is skipped.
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

	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	stun := flag.String("stun", "", "STUN server for peers outside the LAN, e.g. stun:stun.l.google.com:19302")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-webrtc [-listen :8080] [-stun url] rtsp://...")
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
	var opts webrtcv4.Options
	if *stun != "" {
		opts.ICEServers = []string{*stun}
	}
	log.Printf("open http://%s", ln.Addr())
	if err := run(ctx, flag.Arg(0), ln, opts); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, url string, ln net.Listener, opts webrtcv4.Options) error {
	// One RTSP session feeds a queue that keeps the newest GOP, so every
	// new viewer starts at a key frame at once.
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	codecs, err := src.Streams()
	if err != nil {
		return err
	}
	for i, c := range codecs {
		if !webrtcv4.Supported(c) {
			log.Printf("track %d: %v cannot be sent over WebRTC, skipped", i, c.Type())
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
			queue.WritePacket(pkt)
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	// POST /offer: SDP offer in, SDP answer out.
	mux.HandleFunc("POST /offer", func(w http.ResponseWriter, r *http.Request) {
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(opts)
		answer, err := m.Answer(r.Context(), codecs, string(offer))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go serve(ctx, m, queue)
		w.Header().Set("Content-Type", "application/sdp")
		io.WriteString(w, answer)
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

// serve copies packets to one peer from its first connected moment until
// it goes away or the program stops.
func serve(ctx context.Context, m *webrtcv4.Muxer, queue *pubsub.Queue) {
	defer m.Close()
	select {
	case <-m.Connected():
	case <-m.Done(): // failed or timed out (Options.ConnectTimeout)
		return
	case <-ctx.Done():
		return
	}
	cursor := queue.Oldest() // the cached GOP: picture at once
	defer cursor.Close()
	go func() {
		select {
		case <-m.Done():
		case <-ctx.Done():
		}
		cursor.Close()
	}()
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil {
			return
		}
		if err := m.WritePacket(pkt); err != nil {
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>rtsp-to-webrtc</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script>
(async () => {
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
  const res = await fetch('/offer', { method: 'POST', body: pc.localDescription.sdp });
  await pc.setRemoteDescription({ type: 'answer', sdp: await res.text() });
})();
</script>
`
