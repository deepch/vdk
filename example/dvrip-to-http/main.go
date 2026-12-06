// Command dvrip-to-http serves a DVR-IP (Xiongmai) camera over plain HTTP
// as live Matroska. Every request opens its own session to the device and
// gets the stream from the next key frame: VLC, ffplay, mpv or ffmpeg can
// open the URL, and so can any program that reads MKV from a pipe.
//
//	go run ./example/dvrip-to-http -listen :8080 dvrip://admin:password@192.168.1.10/Main
//	ffplay http://localhost:8080/live.mkv
//	ffmpeg -i http://localhost:8080/live.mkv -t 60 -c copy clip.mkv
//
// The path selects the stream: /live.mkv is the URL's stream, /extra.mkv
// the sub stream (Extra1).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/deepch/vdk/format/dvrip"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP address")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: dvrip-to-http [-listen :8080] dvrip://user:pass@host/Main")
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
	log.Printf("play http://%s/live.mkv", ln.Addr())
	srv := &http.Server{Handler: handler(flag.Arg(0)), BaseContext: func(net.Listener) context.Context { return ctx }}
	go srv.Serve(ln)
	<-ctx.Done()
	srv.Close()
}

// flushWriter sends every write to the client at once; without it the
// HTTP server would hold frames in its buffer.
type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f flushWriter) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if err == nil {
		err = f.rc.Flush()
	}
	return n, err
}

func handler(device string) http.Handler {
	mux := http.NewServeMux()
	serve := func(stream string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u, err := url.Parse(device)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if stream != "" {
				u.Path = "/" + stream
			}
			dctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			c, err := dvrip.DialContext(dctx, u.String(), dvrip.Options{})
			cancel()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer c.Close()
			w.Header().Set("Content-Type", "video/x-matroska")
			w.Header().Set("Cache-Control", "no-store")
			log.Printf("%s: streaming %s", r.RemoteAddr, strings.TrimPrefix(u.Path, "/"))
			// Not seekable: Record writes live Matroska until the client
			// goes away (r.Context) or the device ends the stream. After a
			// codec change the client reconnects and gets the new codecs.
			err = c.Record(r.Context(), flushWriter{w, http.NewResponseController(w)})
			log.Printf("%s: done: %v", r.RemoteAddr, err)
		}
	}
	mux.HandleFunc("GET /live.mkv", serve(""))
	mux.HandleFunc("GET /extra.mkv", serve("Extra1"))
	return mux
}
