// Command relay-to-webrtc serves many RTSP cameras to browsers over WebRTC
// with av/relay, which keeps one session per camera, reconnects after
// errors or silence, and with -ondemand connects a camera only while
// someone watches it. Players use WHEP (WebRTC-HTTP Egress Protocol):
// POST an SDP offer to /whep/{camera}, get the answer back, so OBS, GStreamer
// whepsrc and other WHEP players work as well as the bundled page.
//
//	go run ./example/relay-to-webrtc -listen :8080 -ondemand \
//	    gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
//
// Then open http://localhost:8080 and pick a camera.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/webrtcv4"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	onDemand := flag.Bool("ondemand", false, "connect a camera only while it has viewers")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: relay-to-webrtc [-listen :8080] [-ondemand] name=rtsp://... ...")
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
	log.Printf("open http://%s", ln.Addr())
	srv := &http.Server{Handler: handler(ctx, hub)}
	go srv.Serve(ln)
	<-ctx.Done()
	srv.Close()
	hub.Wait() // every camera session closed
}

func handler(ctx context.Context, hub *relay.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
	})
	mux.HandleFunc("GET /cameras", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(hub.Names())
	})
	// WHEP: offer in, 201 Created with the answer out.
	mux.HandleFunc("POST /whep/{name}", func(w http.ResponseWriter, r *http.Request) {
		st, ok := hub.Get(r.PathValue("name"))
		if !ok {
			http.Error(w, "no such camera", http.StatusNotFound)
			return
		}
		codecs, err := st.Codecs(r.Context()) // starts an on-demand camera
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		offer, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		m := webrtcv4.NewMuxer(webrtcv4.Options{})
		answer, err := m.Answer(r.Context(), codecs, string(offer))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		v := st.Subscribe() // counts as a viewer from now on
		go serve(ctx, m, v)
		w.Header().Set("Content-Type", "application/sdp")
		w.Header().Set("Location", r.URL.Path)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, answer)
	})
	return mux
}

// serve feeds one peer from a relay viewer until either side goes away.
func serve(ctx context.Context, m *webrtcv4.Muxer, v *relay.Viewer) {
	defer m.Close()
	defer v.Close() // the last viewer gone stops an on-demand camera
	select {
	case <-m.Connected():
	case <-m.Done():
		return
	case <-ctx.Done():
		return
	}
	_, gen := v.Codecs()
	for {
		select {
		case pkt := <-v.Packets():
			if codecs, g := v.Codecs(); g != gen {
				// The camera reconnected with new SPS/PPS.
				gen = g
				for i, c := range codecs {
					if c.Type().IsVideo() && m.UpdateCodec(int8(i), c) != nil {
						return
					}
				}
			}
			if m.WritePacket(pkt) != nil {
				return
			}
		case <-m.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

const page = `<!doctype html>
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>relay-to-webrtc</title>
<select id="cam"></select>
<video id="v" autoplay muted playsinline controls style="display:block;width:100%;max-width:960px;background:#000"></video>
<script>
let pc;
async function play(name) {
  if (pc) pc.close();
  pc = new RTCPeerConnection();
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
  const res = await fetch('/whep/' + encodeURIComponent(name), {
    method: 'POST', headers: { 'Content-Type': 'application/sdp' }, body: pc.localDescription.sdp });
  if (res.status !== 201) { alert(await res.text()); return; }
  await pc.setRemoteDescription({ type: 'answer', sdp: await res.text() });
}
(async () => {
  const sel = document.getElementById('cam');
  for (const name of await (await fetch('/cameras')).json()) sel.add(new Option(name, name));
  sel.onchange = () => play(sel.value);
  if (sel.value) play(sel.value);
})();
</script>
`
