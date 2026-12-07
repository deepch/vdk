// Command rtsp-record-schedule records an RTSP camera only during daily
// time windows, e.g. business hours or the night shift. Outside the windows
// the camera is not even connected. Each window gives one Matroska file
// named after its start; a dropped connection is retried and continues in a
// new file.
//
//	go run ./example/rtsp-record-schedule -window 08:00-12:30,13:30-18:00 -days mon-fri rtsp://...
//	go run ./example/rtsp-record-schedule -window 22:00-06:00 rtsp://...   # over midnight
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
	"strings"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mkv"
	"github.com/deepch/vdk/format/rtsp"
)

func main() {
	windows := flag.String("window", "08:00-18:00", "comma separated HH:MM-HH:MM windows, local time")
	days := flag.String("days", "", "weekdays to record, e.g. mon-fri or sat,sun (empty: every day)")
	dir := flag.String("dir", "recordings", "output directory")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-record-schedule [-window 08:00-18:00] [-days mon-fri] [-dir recordings] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	s, err := parseSchedule(*windows, *days)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}

	for ctx.Err() == nil {
		now := time.Now()
		end, ok := s.activeUntil(now)
		if !ok {
			next := s.nextStart(now)
			log.Printf("idle until %s", next.Format(time.DateTime))
			select {
			case <-time.After(time.Until(next)):
			case <-ctx.Done():
			}
			continue
		}
		path := filepath.Join(*dir, now.Format("2006-01-02T15-04-05")+".mkv")
		log.Printf("recording %s until %s", path, end.Format(time.TimeOnly))
		wctx, cancel := context.WithDeadline(ctx, end)
		err := record(wctx, flag.Arg(0), path)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("camera: %v; retrying in 5s", err)
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
			}
		}
	}
}

// window is a daily interval in minutes after midnight; end < start wraps
// over midnight.
type window struct{ start, end int }

type schedule struct {
	windows []window
	days    [7]bool
}

var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func parseSchedule(windows, days string) (*schedule, error) {
	s := &schedule{}
	for _, w := range strings.Split(windows, ",") {
		a, b, ok := strings.Cut(strings.TrimSpace(w), "-")
		start, err1 := parseClock(a)
		end, err2 := parseClock(b)
		if !ok || err1 != nil || err2 != nil || start == end {
			return nil, fmt.Errorf("bad window %q, want HH:MM-HH:MM", w)
		}
		s.windows = append(s.windows, window{start, end})
	}
	if days == "" {
		s.days = [7]bool{true, true, true, true, true, true, true}
		return s, nil
	}
	for _, d := range strings.Split(strings.ToLower(days), ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(d), "-")
		from, to := slices.Index(dayNames, a), slices.Index(dayNames, a)
		if isRange {
			to = slices.Index(dayNames, b)
		}
		if from < 0 || to < 0 {
			return nil, fmt.Errorf("bad day %q", d)
		}
		for i := from; ; i = (i + 1) % 7 {
			s.days[i] = true
			if i == to {
				break
			}
		}
	}
	return s, nil
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

// activeUntil reports whether t is inside a window and when that window
// ends. A window over midnight belongs to the day it starts on.
func (s *schedule) activeUntil(t time.Time) (time.Time, bool) {
	midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	for _, day := range []time.Time{midnight, midnight.AddDate(0, 0, -1)} {
		if !s.days[day.Weekday()] {
			continue
		}
		for _, w := range s.windows {
			start := day.Add(time.Duration(w.start) * time.Minute)
			end := day.Add(time.Duration(w.end) * time.Minute)
			if w.end < w.start {
				end = end.AddDate(0, 0, 1)
			}
			if !t.Before(start) && t.Before(end) {
				return end, true
			}
		}
	}
	return time.Time{}, false
}

// nextStart returns the start of the next window after t.
func (s *schedule) nextStart(t time.Time) time.Time {
	midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	for d := 0; d <= 7; d++ {
		day := midnight.AddDate(0, 0, d)
		if !s.days[day.Weekday()] {
			continue
		}
		var best time.Time
		for _, w := range s.windows {
			start := day.Add(time.Duration(w.start) * time.Minute)
			if start.After(t) && (best.IsZero() || start.Before(best)) {
				best = start
			}
		}
		if !best.IsZero() {
			return best
		}
	}
	return t.Add(24 * time.Hour) // no window at all; parseSchedule prevents it
}

// record writes the camera to path until ctx is done.
func record(ctx context.Context, url, path string) error {
	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(mkv.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	m := mkv.NewMuxer(f)
	if err := m.WriteHeader(keep); err != nil {
		return err
	}
	var t0 time.Duration
	started := false
	var readErr error
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if ctx.Err() == nil {
				readErr = err
			}
			break
		}
		if idx[pkt.Idx] < 0 || !started && !pkt.IsKeyFrame {
			continue
		}
		if !started {
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		if pkt.Time -= t0; pkt.Time < 0 {
			continue
		}
		if err := m.WritePacket(pkt); err != nil {
			return err
		}
	}
	// Close the file properly even when the camera dropped.
	return errors.Join(readErr, m.WriteTrailer(), f.Close())
}
