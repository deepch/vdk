// Command dvrip-to-webrtc plays a DVR-IP (Xiongmai) camera in the browser
// over WebRTC, with sound: these cameras send G.711 A-law audio, which
// WebRTC carries as PCMA without transcoding. One device session feeds all
// viewers through a GOP cache, so a new tab shows a picture at once.
//
//	go run ./example/dvrip-to-webrtc -listen :8080 dvrip://admin:password@192.168.1.10/Main
//
// Then open http://localhost:8080 and click the video to unmute.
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
	"github.com/deepch/vdk/format/dvrip"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: dvrip-to-webrtc [-listen :8080] dvrip://user:pass@host/Main")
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
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, err := dvrip.DialContext(dctx, url, dvrip.Options{})
	cancel()
	if err != nil {
		return err
	}
	defer c.Close()
	codecs, err := c.Streams()
	if err != nil {
		return err
	}
	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1)
	queue.WriteHeader(codecs)
	srcErr := make(chan error, 1)
	go func() {
		defer queue.Close()
		for {
			pkt, err := c.ReadPacket()
			if err == dvrip.ErrCodecDataChange {
				// New SPS/PPS: viewers resume at the next key frame
				// with the new codecs (the muxer calls UpdateCodec).
				if codecs, err := c.Streams(); err == nil {
					queue.WriteHeader(codecs)
				}
				continue
			}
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
	mux.HandleFunc("POST /offer", func(w http.ResponseWriter, r *http.Request) {
		cursor := queue.Oldest()
		codecs, err := cursor.Streams()
		if err != nil {
			cursor.Close()
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(webrtcv4.Options{})
		answer, err := m.Answer(r.Context(), codecs, string(offer))
		if err != nil {
			cursor.Close()
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go serve(ctx, m, cursor)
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
		return fmt.Errorf("device: %w", err)
	}
}

func serve(ctx context.Context, m *webrtcv4.Muxer, cursor *pubsub.QueueCursor) {
	defer m.Close()
	defer cursor.Close()
	select {
	case <-m.Connected():
	case <-m.Done():
		return
	case <-ctx.Done():
		return
	}
	go func() {
		select {
		case <-m.Done():
		case <-ctx.Done():
		}
		cursor.Close()
	}()
	codecs, _ := cursor.Streams()
	for {
		pkt, err := cursor.ReadPacket()
		if err != nil {
			return
		}
		// After a codec change the cursor reports new codecs.
		if now, _ := cursor.Streams(); !avutil.Equal(now, codecs) {
			for i, c := range now {
				if c.Type().IsVideo() && m.UpdateCodec(int8(i), c) != nil {
					return // e.g. H.264 became H.265: the viewer reconnects
				}
			}
			codecs = now
		}
		if m.WritePacket(pkt) != nil {
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>dvrip-to-webrtc</title>
<video id="v" autoplay muted playsinline controls style="width:100%;max-width:960px;background:#000"></video>
<script>
(async () => {
  const v = document.getElementById('v');
  v.onclick = () => { v.muted = false; };
  const pc = new RTCPeerConnection();
  pc.addTransceiver('video', { direction: 'recvonly' });
  pc.addTransceiver('audio', { direction: 'recvonly' });
  const ms = new MediaStream();
  v.srcObject = ms;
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
