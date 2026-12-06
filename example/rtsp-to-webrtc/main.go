// Command rtsp-to-webrtc plays one RTSP camera in any number of browsers:
// one RTSP session, a GOP cache, and one WebRTC peer per browser tab.
//
//	go run ./example/rtsp-to-webrtc -listen :8080 rtsp://user:pass@192.168.1.10/stream
//
// Then open http://localhost:8080. RTSPtoWebRTC is the full version of
// this program, with reconnects, many cameras and on-demand streams.
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: rtsp-to-webrtc [-listen :8080] rtsp://...")
	}

	// One RTSP session feeds a queue that keeps the newest GOP, so every
	// new viewer starts at a key frame at once.
	src, err := rtsp.DialTimeout(flag.Arg(0), 5*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	src.RtspTimeout = 10 * time.Second
	codecs, err := src.Streams()
	if err != nil {
		log.Fatal(err)
	}
	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(1)
	queue.WriteHeader(codecs)
	go func() {
		for {
			pkt, err := src.ReadPacket()
			if err != nil {
				log.Fatal("camera: ", err)
			}
			queue.WritePacket(pkt)
		}
	}()

	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	// POST /offer: SDP offer in, SDP answer out.
	http.HandleFunc("POST /offer", func(w http.ResponseWriter, r *http.Request) {
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(webrtcv4.Options{})
		answer, err := m.Answer(r.Context(), codecs, string(offer))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		go serve(m, queue)
		io.WriteString(w, answer)
	})
	log.Printf("open http://%s", *listen)
	log.Fatal(http.ListenAndServe(*listen, nil))
}

// serve copies packets to one peer from its first connected moment until
// it goes away.
func serve(m *webrtcv4.Muxer, queue *pubsub.Queue) {
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	select {
	case <-m.Connected():
	case <-m.Done():
		return
	case <-ctx.Done():
		return
	}
	cursor := queue.Oldest() // the cached GOP: picture at once
	defer cursor.Close()
	go func() { <-m.Done(); cursor.Close() }()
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
