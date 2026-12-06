// Command rtsp-record-segments records an RTSP camera around the clock into
// files of a fixed length, like a small NVR. A new file starts at the first
// key frame after -segment, so every file plays on its own; files are named
// after the wall-clock time of their first frame, and only the newest -keep
// files are kept.
//
//	go run ./example/rtsp-record-segments -dir rec -segment 10m -keep 144 rtsp://192.168.1.10/stream
//
// -format picks the container: mkv (any camera codec), mp4 (H.264 and AAC
// only) or ts. When the camera changes its codec parameters the current
// file is closed and the next one starts with the new ones.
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
	"slices"
	"sort"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/format"
	"github.com/deepch/vdk/format/mkv"
	"github.com/deepch/vdk/format/mp4"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/deepch/vdk/format/ts"
)

var containers = map[string][]av.CodecType{
	"mkv": mkv.CodecTypes,
	"mp4": mp4.CodecTypes,
	"ts":  ts.CodecTypes,
}

// nameLayout names files after their start time; it sorts by time.
const nameLayout = "2006-01-02T15-04-05"

type config struct {
	dir     string
	format  string
	segment time.Duration
	keep    int
}

func main() {
	var cfg config
	flag.StringVar(&cfg.dir, "dir", "recordings", "output directory")
	flag.StringVar(&cfg.format, "format", "mkv", "container: mkv, mp4 or ts")
	flag.DurationVar(&cfg.segment, "segment", 10*time.Minute, "file length")
	flag.IntVar(&cfg.keep, "keep", 0, "keep only the newest N files (0: keep all)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-record-segments [-dir recordings] [-format mkv] [-segment 10m] [-keep 0] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || containers[cfg.format] == nil {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), cfg); err != nil {
		log.Fatal(err)
	}
}

// segment is one open output file.
type segment struct {
	path  string
	mux   av.MuxCloser
	idx   []int8 // source track -> file track, -1 dropped
	start time.Duration
}

func run(ctx context.Context, url string, cfg config) error {
	format.RegisterAll()
	if err := os.MkdirAll(cfg.dir, 0o755); err != nil {
		return err
	}
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer func() { src.Close() }()
	src.RtspTimeout = 10 * time.Second
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}

	var seg *segment
	closeSeg := func() error {
		if seg == nil {
			return nil
		}
		err := seg.mux.WriteTrailer()
		if cerr := seg.mux.Close(); err == nil {
			err = cerr
		}
		log.Printf("closed %s", seg.path)
		seg = nil
		if err == nil {
			err = prune(cfg)
		}
		return err
	}
	defer closeSeg()

	// wall maps stream time to the wall clock for file names.
	var wall time.Time
	var wall0 time.Duration
	hasVideo := slices.ContainsFunc(streams, func(c av.CodecData) bool { return c.Type().IsVideo() })

	for {
		pkt, err := src.ReadPacket()
		if errors.Is(err, rtsp.ErrCodecDataChange) {
			if err := closeSeg(); err != nil {
				return err
			}
			// HandleCodecDataChange reconnects with the new parameters.
			if src, err = src.HandleCodecDataChange(); err != nil {
				return err
			}
			if streams, err = src.Streams(); err != nil {
				return err
			}
			log.Print("codec parameters changed")
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return closeSeg()
			}
			return err
		}
		if wall.IsZero() {
			wall, wall0 = time.Now(), pkt.Time
		}
		cut := !hasVideo || (streams[pkt.Idx].Type().IsVideo() && pkt.IsKeyFrame)
		if seg != nil && cut && pkt.Time-seg.start >= cfg.segment {
			if err := closeSeg(); err != nil {
				return err
			}
		}
		if seg == nil {
			if !cut {
				continue // wait for a key frame to start a file
			}
			name := wall.Add(pkt.Time - wall0).Format(nameLayout) + "." + cfg.format
			if seg, err = newSegment(filepath.Join(cfg.dir, name), streams, cfg.format, pkt.Time); err != nil {
				return err
			}
			log.Printf("recording %s", seg.path)
		}
		i := seg.idx[pkt.Idx]
		if i < 0 {
			continue
		}
		pkt.Idx = i
		if pkt.Time -= seg.start; pkt.Time < 0 {
			continue
		}
		if err := seg.mux.WritePacket(pkt); err != nil {
			return err
		}
	}
}

func newSegment(path string, streams []av.CodecData, format string, start time.Duration) (*segment, error) {
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(containers[format], s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		}
	}
	if len(keep) == 0 {
		return nil, fmt.Errorf("no track fits in %s", format)
	}
	m, err := avutil.Create(path) // the extension picks the muxer
	if err != nil {
		return nil, err
	}
	if err := m.WriteHeader(keep); err != nil {
		m.Close()
		return nil, err
	}
	return &segment{path: path, mux: m, idx: idx, start: start}, nil
}

// prune deletes the oldest recordings beyond cfg.keep.
func prune(cfg config) error {
	if cfg.keep <= 0 {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(cfg.dir, "*."+cfg.format))
	if err != nil {
		return err
	}
	sort.Strings(files) // names are times: oldest first
	for len(files) > cfg.keep {
		log.Printf("removing %s", files[0])
		if err := os.Remove(files[0]); err != nil {
			return err
		}
		files = files[1:]
	}
	return nil
}
