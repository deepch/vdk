// Command rtmp-record-server accepts RTMP publishers and records every
// stream into its own file, named after the stream path and the time it
// started: publishing to rtmp://host/live/cam1 writes
// recordings/live_cam1_2026-12-06T10-00-00.mkv. Several streams record at
// once; a file is finished when its publisher disconnects.
//
//	go run ./example/rtmp-record-server -listen :1935 -dir recordings -format mkv
//	ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/cam1
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	listen := flag.String("listen", ":1935", "RTMP address")
	dir := flag.String("dir", "recordings", "output directory")
	ext := flag.String("format", "mkv", "container: mkv, flv, mp4 (H.264/AAC only) or ts")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-record-server [-listen :1935] [-dir recordings] [-format mkv]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}
	log.Printf("publish to rtmp://%s/app/stream", *listen)
	log.Fatal(newServer(*listen, *dir, *ext).ListenAndServe())
}

func newServer(addr, dir, ext string) *rtmp.Server {
	format.RegisterAll()
	return &rtmp.Server{
		Addr: addr,
		HandlePublish: func(conn *rtmp.Conn) {
			defer conn.Close()
			name := strings.ReplaceAll(strings.Trim(conn.URL.Path, "/"), "/", "_")
			path := filepath.Join(dir, fmt.Sprintf("%s_%s.%s", name, time.Now().Format("2006-01-02T15-04-05"), ext))
			if err := record(conn, path); err != nil {
				log.Printf("%s: %v", path, err)
				return
			}
			log.Printf("%s: done", path)
		},
	}
}

func record(conn *rtmp.Conn, path string) error {
	dst, err := avutil.Create(path) // the extension picks the muxer
	if err != nil {
		return err
	}
	defer dst.Close()
	log.Printf("%s: recording", path)
	// CopyFile: Streams/WriteHeader, every packet until the publisher
	// leaves, then WriteTrailer. A disconnect is the normal end.
	if err := avutil.CopyFile(dst, conn); err != nil {
		log.Printf("%s: %v", path, err)
		if err := dst.WriteTrailer(); err != nil {
			return err
		}
	}
	return dst.Close()
}
