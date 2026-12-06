// Command file-to-hls packages a media file as video-on-demand HLS with
// MPEG-TS segments: an index.m3u8 playlist and seg-000.ts, seg-001.ts ...
// Segments end at key frames after -segment. Copy the directory to any
// web server (or use -serve) and play it with Safari, hls.js, VLC or a TV.
//
//	go run ./example/file-to-hls -segment 6s -o vod clip.mp4
//	go run ./example/file-to-hls -o vod -serve :8080 clip.mp4   # then open http://localhost:8080/index.m3u8
//
// For live streams use format/hls instead (see rtsp-to-hls).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/ts"
)

func main() {
	dir := flag.String("o", "hls", "output directory")
	segment := flag.Duration("segment", 6*time.Second, "minimum segment length")
	serve := flag.String("serve", "", "serve the directory on this HTTP address when done")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: file-to-hls [-o hls] [-segment 6s] [-serve :8080] input")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	n, err := run(flag.Arg(0), *dir, *segment)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s/index.m3u8 with %d segments", *dir, n)
	if *serve != "" {
		log.Printf("serving http://%s/index.m3u8", *serve)
		log.Fatal(http.ListenAndServe(*serve, http.FileServer(http.Dir(*dir))))
	}
}

type seg struct {
	name string
	dur  time.Duration
}

func run(in, dir string, segment time.Duration) (int, error) {
	format.RegisterAll()
	src, err := avutil.Open(in)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	streams, err := src.Streams()
	if err != nil {
		return 0, err
	}
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	video := -1
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(ts.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			if s.Type().IsVideo() && video < 0 {
				video = len(keep)
			}
			keep = append(keep, s)
		}
	}
	if video < 0 {
		return 0, errors.New("no H.264 or H.265 video")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}

	var segs []seg
	var f *os.File
	var mux *ts.Muxer
	var start, last time.Duration
	finish := func(end time.Duration) error {
		if f == nil {
			return nil
		}
		segs = append(segs, seg{filepath.Base(f.Name()), end - start})
		err := errors.Join(mux.WriteTrailer(), f.Close())
		f = nil
		return err
	}
	for {
		pkt, err := src.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		pkt.Idx = idx[pkt.Idx]
		if int(pkt.Idx) == video && pkt.IsKeyFrame && (f == nil || pkt.Time-start >= segment) {
			if err := finish(pkt.Time); err != nil {
				return 0, err
			}
			name := filepath.Join(dir, fmt.Sprintf("seg-%03d.ts", len(segs)))
			if f, err = os.Create(name); err != nil {
				return 0, err
			}
			// Each segment starts with PAT/PMT, so it decodes on its own.
			// Timestamps continue across segments, as HLS expects.
			mux = ts.NewMuxer(f)
			if err := mux.WriteHeader(keep); err != nil {
				return 0, err
			}
			start = pkt.Time
		}
		if f == nil {
			continue
		}
		if err := mux.WritePacket(pkt); err != nil {
			return 0, err
		}
		if int(pkt.Idx) == video {
			last = pkt.Time + max(pkt.Duration, 40*time.Millisecond)
		}
	}
	if err := finish(last); err != nil {
		return 0, err
	}
	return len(segs), os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte(playlist(segs)), 0o644)
}

func playlist(segs []seg) string {
	target := 0.0
	for _, s := range segs {
		target = max(target, math.Ceil(s.dur.Seconds()))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n", int(target))
	for _, s := range segs {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s\n", s.dur.Seconds(), s.name)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}
