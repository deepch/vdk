// Command file-to-webrtc plays a media file to any number of browsers over
// WebRTC as if it were a live camera: the file is read in real time in a
// loop and every viewer joins the same broadcast at the newest key frame.
// Handy as a test source for a WebRTC player, or as a looping screen.
//
//	go run ./example/file-to-webrtc -listen :8080 clip.mp4
//
// Then open http://localhost:8080. The file needs H.264 video (or H.265
// for browsers that decode it); Opus or 8 kHz G.711 audio is sent too,
// AAC is skipped. Encode without B-frames: WebRTC sends frames in decode
// order.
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

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-to-webrtc [-listen :8080] file")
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

func run(ctx context.Context, file string, ln net.Listener) error {
	format.RegisterAll()
	src, err := avutil.Open(file)
	if err != nil {
		return err
	}
	codecs, err := src.Streams()
	src.Close()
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
	playErr := make(chan error, 1)
	go func() {
		defer queue.Close()
		playErr <- broadcast(ctx, file, queue)
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	mux.HandleFunc("POST /offer", func(w http.ResponseWriter, r *http.Request) {
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(webrtcv4.Options{})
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
	case err := <-playErr:
		return err
	}
}

// broadcast plays the file into the queue in real time, over and over,
// with one continuous timeline.
func broadcast(ctx context.Context, file string, queue *pubsub.Queue) error {
	start := time.Now()
	var offset time.Duration
	for ctx.Err() == nil {
		src, err := avutil.Open(file)
		if err != nil {
			return err
		}
		if _, err := src.Streams(); err != nil {
			src.Close()
			return err
		}
		end := offset
		first := true
		var t0 time.Duration
		for {
			pkt, err := src.ReadPacket()
			if err != nil {
				break // io.EOF: start over
			}
			if first {
				t0, first = pkt.Time, false
			}
			pkt.Time = offset + pkt.Time - t0
			select {
			case <-time.After(time.Until(start.Add(pkt.Time))):
			case <-ctx.Done():
				src.Close()
				return nil
			}
			queue.WritePacket(pkt)
			end = max(end, pkt.Time+max(pkt.Duration, 20*time.Millisecond))
		}
		src.Close()
		if end == offset {
			return fmt.Errorf("%s has no packets", file)
		}
		offset = end
	}
	return nil
}

func serve(ctx context.Context, m *webrtcv4.Muxer, queue *pubsub.Queue) {
	defer m.Close()
	select {
	case <-m.Connected():
	case <-m.Done():
		return
	case <-ctx.Done():
		return
	}
	cursor := queue.Oldest()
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
		if err != nil || m.WritePacket(pkt) != nil {
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>file-to-webrtc</title>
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
