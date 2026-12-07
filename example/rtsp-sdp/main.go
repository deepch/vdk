// Command rtsp-sdp asks an RTSP server for its session description
// (OPTIONS and DESCRIBE only, nothing is played) and prints what the
// client understood of every media: codec, payload type, clock rate,
// control URL and the parameter sets carried in the SDP.
//
//	go run ./example/rtsp-sdp rtsp://user:pass@192.168.1.10/stream
package main

import (
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	verbose := flag.Bool("v", false, "also print the RTSP dialogue with the raw SDP")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-sdp [-v] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *verbose); err != nil {
		log.Fatal(err)
	}
}

func run(w io.Writer, url string, verbose bool) error {
	c, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.RtspTimeout = 10 * time.Second
	c.DebugRtsp = verbose
	if err := c.Options(); err != nil {
		return err
	}
	medias, err := c.Describe()
	if err != nil {
		return err
	}
	for i, m := range medias {
		fmt.Fprintf(w, "media %d: %s %v, payload type %d, clock %d Hz", i, m.AVType, m.Type, m.PayloadType, m.TimeScale)
		if m.ChannelCount > 0 {
			fmt.Fprintf(w, ", %d ch", m.ChannelCount)
		}
		fmt.Fprintln(w)
		if m.Control != "" {
			fmt.Fprintf(w, "  control: %s\n", m.Control)
		}
		if m.FPS > 0 {
			fmt.Fprintf(w, "  framerate: %d\n", m.FPS)
		}
		for _, ps := range m.SpropParameterSets {
			fmt.Fprintf(w, "  sprop: %s\n", base64.StdEncoding.EncodeToString(ps))
		}
		for _, p := range []struct {
			name string
			b    []byte
		}{{"vps", m.SpropVPS}, {"sps", m.SpropSPS}, {"pps", m.SpropPPS}} {
			if len(p.b) > 0 {
				fmt.Fprintf(w, "  sprop-%s: %s\n", p.name, base64.StdEncoding.EncodeToString(p.b))
			}
		}
		if len(m.Config) > 0 {
			fmt.Fprintf(w, "  config: %s\n", hex.EncodeToString(m.Config))
		}
		if m.MP2T {
			fmt.Fprintln(w, "  payload: MPEG-TS (RFC 2250)")
		}
	}
	// Leave politely; the session was never played.
	c.Teardown()
	return nil
}
