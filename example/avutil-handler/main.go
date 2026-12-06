// Command avutil-handler extends av/avutil with formats of your own. avutil
// picks a muxer or demuxer by URL scheme or file extension from a list of
// handlers; format.RegisterAll adds the built-in ones and Handlers.Add adds
// more. This program registers two:
//
//   - ".h264" and ".h265": a muxer that writes an Annex B elementary
//     stream (the video track only),
//   - "null:": a muxer that writes nothing and counts packets, like
//     ffmpeg -f null, to measure how fast a source can be read.
//
// After that avutil.Create and avutil.CopyFile work with them like with any
// built-in format:
//
//	go run ./example/avutil-handler clip.mp4 clip.h264
//	go run ./example/avutil-handler rtsp://192.168.1.10/stream null:
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: avutil-handler input output.h264|output.h265|null:")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	register()
	if err := run(flag.Arg(0), flag.Arg(1)); err != nil {
		log.Fatal(err)
	}
}

// register adds the built-in formats and the two custom handlers.
func register() {
	format.RegisterAll()
	for _, ext := range []string{".h264", ".h265"} {
		avutil.DefaultHandlers.Add(func(h *avutil.RegisterHandler) {
			h.Ext = ext
			h.WriterMuxer = func(w io.Writer) av.Muxer { return &annexBMuxer{w: bufio.NewWriter(w)} }
			h.CodecTypes = []av.CodecType{av.H264, av.H265}
		})
	}
	avutil.DefaultHandlers.Add(func(h *avutil.RegisterHandler) {
		h.UrlMuxer = func(uri string) (bool, av.MuxCloser, error) {
			if !strings.HasPrefix(uri, "null:") {
				return false, nil, nil // not ours: avutil tries the next handler
			}
			return true, &nullMuxer{}, nil
		}
	})
}

func run(in, out string) error {
	src, err := avutil.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := avutil.Create(out) // picks our handler for .h264 or null:
	if err != nil {
		return err
	}
	defer dst.Close()
	start := time.Now()
	if err := avutil.CopyFile(dst, src); err != nil { // header, packets, trailer
		return err
	}
	log.Printf("copied in %v", time.Since(start).Round(time.Millisecond))
	return dst.Close()
}

// annexBMuxer writes the first H.264/H.265 track with start codes and the
// parameter sets before every key frame.
type annexBMuxer struct {
	w      *bufio.Writer
	video  int8
	params [][]byte
}

func (m *annexBMuxer) WriteHeader(streams []av.CodecData) error {
	m.video = -1
	for i, s := range streams {
		switch c := s.(type) {
		case h264parser.CodecData:
			m.video, m.params = int8(i), [][]byte{c.SPS(), c.PPS()}
		case h265parser.CodecData:
			m.video, m.params = int8(i), [][]byte{c.VPS(), c.SPS(), c.PPS()}
		default:
			continue
		}
		return nil
	}
	return fmt.Errorf("no H.264 or H.265 track")
}

func (m *annexBMuxer) WritePacket(pkt av.Packet) error {
	if pkt.Idx != m.video {
		return nil
	}
	nalus, _ := h264parser.SplitNALUs(pkt.Data)
	if pkt.IsKeyFrame {
		nalus = append(m.params, nalus...)
	}
	for _, n := range nalus {
		m.w.Write([]byte{0, 0, 0, 1})
		if _, err := m.w.Write(n); err != nil {
			return err
		}
	}
	return nil
}

func (m *annexBMuxer) WriteTrailer() error { return m.w.Flush() }

// nullMuxer counts what it is given.
type nullMuxer struct {
	streams        []av.CodecData
	packets, bytes int
	last           time.Duration
}

func (m *nullMuxer) WriteHeader(streams []av.CodecData) error {
	m.streams = streams
	return nil
}

func (m *nullMuxer) WritePacket(pkt av.Packet) error {
	m.packets++
	m.bytes += len(pkt.Data)
	m.last = max(m.last, pkt.Time)
	return nil
}

func (m *nullMuxer) WriteTrailer() error {
	fmt.Printf("null: %d tracks, %d packets, %d bytes, %v of media\n", len(m.streams), m.packets, m.bytes, m.last)
	return nil
}

func (m *nullMuxer) Close() error { return nil }
