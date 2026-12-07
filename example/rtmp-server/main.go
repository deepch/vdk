// Command rtmp-server is a small RTMP server: OBS, ffmpeg or a camera
// publishes to rtmp://host/app/stream and any number of players watch the
// same URL. Every stream has a pubsub queue with the newest GOP, so a player
// that joins gets a picture at once.
//
//	go run ./example/rtmp-server -listen :1935
//	ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test
//	ffplay rtmp://localhost/live/test
package main

import (
	"flag"
	"fmt"
	"log"
	"sync"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	listen := flag.String("listen", ":1935", "RTMP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-server [-listen :1935]")
		flag.PrintDefaults()
	}
	flag.Parse()
	log.Printf("listening on rtmp://%s", *listen)
	log.Fatal(newServer(*listen).ListenAndServe())
}

// hub maps stream paths (/app/stream) to the queue of their publisher.
type hub struct {
	mu      sync.Mutex
	streams map[string]*pubsub.Queue
}

func newServer(addr string) *rtmp.Server {
	h := &hub{streams: map[string]*pubsub.Queue{}}
	return &rtmp.Server{
		Addr:          addr,
		HandlePublish: h.publish,
		HandlePlay:    h.play,
	}
}

func (h *hub) publish(conn *rtmp.Conn) {
	defer conn.Close()
	path := conn.URL.Path
	codecs, err := conn.Streams()
	if err != nil {
		log.Printf("publish %s: %v", path, err)
		return
	}
	q := pubsub.NewQueue()
	q.SetMaxGopCount(1)
	q.WriteHeader(codecs)

	h.mu.Lock()
	if _, busy := h.streams[path]; busy {
		h.mu.Unlock()
		log.Printf("publish %s: already publishing, rejected", path)
		return
	}
	h.streams[path] = q
	h.mu.Unlock()
	log.Printf("publish %s: %v", path, codecTypes(codecs))

	defer func() {
		h.mu.Lock()
		delete(h.streams, path)
		h.mu.Unlock()
		q.Close() // ends every player of this stream
		log.Printf("publish %s: ended", path)
	}()
	avutil.CopyPackets(q, conn) // until the publisher disconnects
}

func (h *hub) play(conn *rtmp.Conn) {
	defer conn.Close()
	path := conn.URL.Path
	h.mu.Lock()
	q := h.streams[path]
	h.mu.Unlock()
	if q == nil {
		log.Printf("play %s: no such stream", path)
		return
	}
	log.Printf("play %s: %s", path, conn.NetConn().RemoteAddr())
	cursor := q.Oldest()
	defer cursor.Close()
	// WriteHeader, packets, WriteTrailer.
	if err := avutil.CopyFile(conn, cursor); err != nil {
		log.Printf("play %s: %v", path, err)
	}
}

// codecTypes lists the codec names of the tracks, e.g. [H264 AAC].
func codecTypes(codecs []av.CodecData) []av.CodecType {
	types := make([]av.CodecType, len(codecs))
	for i, c := range codecs {
		types[i] = c.Type()
	}
	return types
}
