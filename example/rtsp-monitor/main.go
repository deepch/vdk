// Command rtsp-monitor watches many RTSP cameras at once and reports
// whether each one is up, with its codec, resolution, frame rate and
// bitrate. It prints a table every -interval and serves the same data as
// JSON at /status for a dashboard or an alerting script.
//
//	go run ./example/rtsp-monitor -listen :8080 gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
//	curl localhost:8080/status
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp"
)

// Status is what the monitor knows about one camera.
type Status struct {
	Name       string    `json:"name"`
	Up         bool      `json:"up"`
	Error      string    `json:"error,omitempty"`
	Codecs     []string  `json:"codecs,omitempty"`
	FPS        float64   `json:"fps"`
	Kbps       float64   `json:"kbps"`
	LastPacket time.Time `json:"last_packet,omitzero"`
	Reconnects int       `json:"reconnects"`
}

type monitor struct {
	mu     sync.Mutex
	status map[string]*Status
}

func (m *monitor) update(name string, f func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m.status[name])
}

func (m *monitor) snapshot() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for _, s := range m.status {
		c := *s
		if c.Up && time.Since(c.LastPacket) > 5*time.Second {
			c.Up, c.Error = false, "silent"
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func main() {
	listen := flag.String("listen", "", "serve JSON status on this HTTP address, e.g. :8080")
	interval := flag.Duration("interval", 10*time.Second, "print the table this often")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-monitor [-listen :8080] [-interval 10s] [name=]rtsp://... ...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := start(ctx, flag.Args())
	if *listen != "" {
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			log.Fatal(err)
		}
		go http.Serve(ln, m)
	}
	t := time.NewTicker(*interval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.print(os.Stdout)
		case <-ctx.Done():
			return
		}
	}
}

// start begins watching the cameras given as name=url or url.
func start(ctx context.Context, cameras []string) *monitor {
	m := &monitor{status: map[string]*Status{}}
	for i, arg := range cameras {
		name, url, ok := strings.Cut(arg, "=")
		if !ok || strings.Contains(name, "/") {
			name, url = fmt.Sprintf("cam%d", i+1), arg
		}
		m.status[name] = &Status{Name: name}
		go m.watch(ctx, name, url)
	}
	return m
}

// watch keeps one camera connected and measures it.
func (m *monitor) watch(ctx context.Context, name, url string) {
	for ctx.Err() == nil {
		err := m.measure(ctx, name, url)
		m.update(name, func(s *Status) {
			s.Up, s.Error, s.FPS, s.Kbps = false, err.Error(), 0, 0
			s.Reconnects++
		})
		select {
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
	}
}

func (m *monitor) measure(ctx context.Context, name, url string) error {
	c, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.RtspTimeout = 10 * time.Second
	defer context.AfterFunc(ctx, func() { c.Close() })()
	streams, err := c.Streams()
	if err != nil {
		return err
	}
	var codecs []string
	video := -1
	for i, s := range streams {
		if v, ok := s.(av.VideoCodecData); ok {
			codecs = append(codecs, fmt.Sprintf("%v %dx%d", v.Type(), v.Width(), v.Height()))
			if video < 0 {
				video = i
			}
		} else {
			codecs = append(codecs, s.Type().String())
		}
	}
	m.update(name, func(s *Status) { s.Up, s.Error, s.Codecs = true, "", codecs })

	// Rates over windows of one second of wall time.
	frames, bytes := 0, 0
	window := time.Now()
	for {
		pkt, err := c.ReadPacket()
		if err != nil {
			return err
		}
		bytes += len(pkt.Data)
		if int(pkt.Idx) == video {
			frames++
		}
		now := time.Now()
		m.update(name, func(s *Status) { s.LastPacket = now })
		if d := now.Sub(window).Seconds(); d >= 1 {
			fps, kbps := float64(frames)/d, float64(bytes)*8/d/1000
			m.update(name, func(s *Status) { s.FPS, s.Kbps = fps, kbps })
			frames, bytes, window = 0, 0, now
		}
	}
}

// ServeHTTP serves the status as JSON.
func (m *monitor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(m.snapshot())
}

func (m *monitor) print(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CAMERA\tSTATE\tCODECS\tFPS\tKBIT/S\tRECONNECTS")
	for _, s := range m.snapshot() {
		state := "up"
		if !s.Up {
			state = "DOWN " + s.Error
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%.1f\t%.0f\t%d\n", s.Name, state, strings.Join(s.Codecs, ", "), s.FPS, s.Kbps, s.Reconnects)
	}
	tw.Flush()
}
