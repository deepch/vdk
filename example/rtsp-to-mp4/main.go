// Command rtsp-to-mp4 records an RTSP stream into an MP4 file. Recording
// starts at a key frame; tracks MP4 cannot hold (G.711, Opus) are dropped.
//
//	go run ./example/rtsp-to-mp4 -d 30s -o clip.mp4 rtsp://user:pass@192.168.1.10/stream
package main

import (
	"flag"
	"log"
	"os"
	"slices"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mp4"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	dur := flag.Duration("d", 10*time.Second, "length of the recording")
	out := flag.String("o", "out.mp4", "output file")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: rtsp-to-mp4 [-d 10s] [-o out.mp4] rtsp://...")
	}

	src, err := rtsp.DialTimeout(flag.Arg(0), 5*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	streams, err := src.Streams()
	if err != nil {
		log.Fatal(err)
	}

	// Keep the tracks MP4 supports; idx maps source to output index.
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mp4.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		} else {
			log.Printf("track %d: %v is not supported in MP4, dropped", i, s.Type())
		}
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	dst := mp4.NewMuxer(f)
	if err := dst.WriteHeader(keep); err != nil {
		log.Fatal(err)
	}

	var started bool
	var t0 time.Duration
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			log.Fatal(err)
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if !started {
			if !pkt.IsKeyFrame {
				continue // a recording must start with a decodable picture
			}
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		pkt.Time -= t0
		if pkt.Time < 0 {
			continue // audio from before the first key frame
		}
		if pkt.Time > *dur {
			break
		}
		if err := dst.WritePacket(pkt); err != nil {
			log.Fatal(err)
		}
	}
	if err := dst.WriteTrailer(); err != nil { // writes the moov index
		log.Fatal(err)
	}
	log.Printf("wrote %s", *out)
}
