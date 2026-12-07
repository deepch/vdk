// Command dvrip-to-mkv records a DVR-IP (Xiongmai) camera into Matroska
// with dvrip.Client.Record: H.264 or H.265 with G.711 A-law audio, as the
// device sends it. A recording starts at a key frame and ends after -d, on
// Ctrl+C, or when the device ends the stream. When the device changes its
// video parameters (e.g. a new resolution set in its web page), Record
// stops and the next file continues with the new ones.
//
//	go run ./example/dvrip-to-mkv -d 1m dvrip://admin:password@192.168.1.10/Main
//
// Files are named after the time they start: cam-2026-12-06T10-00-00.000.mkv.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/deepch/vdk/format/dvrip"
)

func main() {
	dur := flag.Duration("d", 0, "length of the recording (0: until Ctrl+C)")
	dir := flag.String("dir", ".", "output directory")
	prefix := flag.String("prefix", "cam", "file name prefix")
	noAudio := flag.Bool("noaudio", false, "record video only")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: dvrip-to-mkv [-d 0] [-dir .] [-prefix cam] [-noaudio] dvrip://user:pass@host/Main")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *dur > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *dur)
		defer cancel()
	}
	files, err := run(ctx, flag.Arg(0), *dir, *prefix, dvrip.Options{DisableAudio: *noAudio})
	for _, f := range files {
		log.Printf("wrote %s", f)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// run records until ctx is done or the device ends the stream, starting a
// new file after every codec change. It returns the files written.
func run(ctx context.Context, url, dir, prefix string, opts dvrip.Options) ([]string, error) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, err := dvrip.DialContext(dctx, url, opts)
	cancel()
	if err != nil {
		return nil, err
	}
	defer c.Close()

	var files []string
	for {
		name := filepath.Join(dir, prefix+"-"+time.Now().Format("2006-01-02T15-04-05.000")+".mkv")
		f, err := os.Create(name)
		if err != nil {
			return files, err
		}
		// A seekable file gets Cues and a duration.
		err = c.Record(ctx, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		files = append(files, name)
		switch {
		case errors.Is(err, dvrip.ErrCodecDataChange):
			log.Print("video parameters changed, starting a new file")
			continue
		case err == nil: // the device ended the stream
			return files, nil
		case ctx.Err() != nil: // -d elapsed or Ctrl+C: the file is complete
			return files, nil
		default:
			return files, err
		}
	}
}
