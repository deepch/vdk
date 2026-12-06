package whep_test

import (
	"log"
	"net/http"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/deepch/vdk/format/whep"
)

// One RTSP camera to any number of WHEP viewers at /whep/cam1.
func Example() {
	src, err := rtsp.Dial("rtsp://user:pass@192.168.1.10/stream")
	if err != nil {
		log.Fatal(err)
	}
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
				log.Fatal(err)
			}
			queue.WritePacket(pkt)
		}
	}()

	srv := &whep.Server{
		Options: whep.Options{ICEServers: []string{"turn:turn.example.com:3478"}, ICEUsername: "u", ICECredential: "p"},
		Token:   "secret",
		Open: func(name string) (av.DemuxCloser, error) {
			if name != "cam1" {
				return nil, whep.ErrNotFound
			}
			return queue.DelayedGopCount(1), nil // starts at the cached key frame
		},
	}
	http.Handle("/whep/", http.StripPrefix("/whep/", srv))
	log.Fatal(http.ListenAndServe(":8080", nil))
}
