// Command rtmp-record-server accepts RTMP publishers and records every
// stream into its own file, named after the stream path and the time it
// started: publishing to rtmp://host/live/cam1 writes
// recordings/live_cam1_2026-12-06T10-00-00.mkv. Several streams record at
// once; a file is finished when its publisher disconnects, and on Ctrl+C
// the open files are finished before the program exits.
//
//	go run ./example/rtmp-record-server -listen :1935 -dir recordings -format mkv
//	ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/cam1
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/rtmp"
)

func main() {
	listen := flag.String("listen", ":1935", "RTMP address")
	dir := flag.String("dir", "recordings", "output directory")
	ext := flag.String("format", "mkv", "container: mkv, flv, mp4 (H.264, AAC, G.711 only) or ts")
	timeout := flag.Duration("timeout", 10*time.Second, "end a recording when its publisher sends nothing this long")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtmp-record-server [-listen :1935] [-dir recordings] [-format mkv] [-timeout 10s]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var recordings sync.WaitGroup
	srv := newServer(ctx, *listen, *dir, *ext, *timeout, &recordings)
	go func() { log.Fatal(srv.ListenAndServe()) }()
	log.Printf("publish to rtmp://%s/app/stream", *listen)
	<-ctx.Done()
	// rtmp.Server cannot stop listening, but every handler watches ctx:
	// it closes its connection, CopyFile returns and the file gets its
	// trailer (index, duration) before we exit.
	recordings.Wait()
}

func newServer(ctx context.Context, addr, dir, ext string, timeout time.Duration, recordings *sync.WaitGroup) *rtmp.Server {
	format.RegisterAll()
	return &rtmp.Server{
		Addr: addr,
		HandlePublish: func(conn *rtmp.Conn) {
			defer conn.Close()
			if ctx.Err() != nil {
				return // shutting down
			}
			recordings.Add(1)
			defer recordings.Done()
			defer context.AfterFunc(ctx, func() { conn.Close() })()
			name := strings.ReplaceAll(strings.Trim(conn.URL.Path, "/"), "/", "_")
			path := filepath.Join(dir, fmt.Sprintf("%s_%s.%s", name, time.Now().Format("2006-01-02T15-04-05"), ext))
			if err := record(deadlineConn{conn, timeout}, path); err != nil {
				log.Printf("%s: %v", path, err)
				return
			}
			log.Printf("%s: done", path)
		},
	}
}

// deadlineConn ends a read that waits longer than timeout. A publisher
// that vanishes without closing its TCP connection (power loss, a NAT
// that dropped the mapping, a lost RST) would otherwise keep the
// recording open forever.
type deadlineConn struct {
	*rtmp.Conn
	timeout time.Duration
}

func (c deadlineConn) Streams() ([]av.CodecData, error) {
	c.NetConn().SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Streams()
}

func (c deadlineConn) ReadPacket() (av.Packet, error) {
	c.NetConn().SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.ReadPacket()
}

func record(conn av.Demuxer, path string) error {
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
