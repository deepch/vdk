// Package relay keeps one source session (an RTSP camera, or MPEG-TS over
// SRT for srt:// URLs) per
// stream and fans its packets out to any number of viewers.
//
// A Hub holds named streams. A stream connects when it is added
// (always-on) or when the first viewer asks for it (on-demand),
// reconnects after errors or silence, and disconnects an on-demand
// source once nobody has watched for Options.IdleTimeout. Viewers read
// whole frames through an av/pubsub queue: they start at a key frame
// (the cached one of an always-on stream, so the picture appears at once)
// and a slow viewer skips to the newest key frame instead of slowing the
// source or the other viewers.
//
//	hub := relay.NewHub(ctx, relay.Options{})
//	hub.Add("garage", relay.Config{URL: "rtsp://...", OnDemand: true})
//	st, _ := hub.Get("garage")
//	codecs, err := st.Codecs(ctx) // starts the stream, waits for SPS/PPS
//	v := st.Subscribe()
//	defer v.Close()
//	for pkt := range v.Packets() { ... }
package relay

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// Errors reported by streams.
var (
	ErrNotFound     = errors.New("stream not found")
	ErrNotReady     = errors.New("stream codecs are not ready")
	ErrNoViewers    = errors.New("on-demand stream has no viewers")
	ErrNoPackets    = errors.New("no packets from the source")
	ErrDisconnected = errors.New("source disconnected")
)

// Config describes one stream source.
type Config struct {
	URL          string // rtsp://, rtsps:// or srt:// (format/srt URL keys)
	OnDemand     bool   // connect only while somebody watches
	DisableAudio bool   // do not set up the audio track
	Debug        bool   // log the RTSP dialogue
	UDP          bool   // ask for RTP over UDP from the start
	InsecureTLS  bool   // rtsps: accept any certificate (self-signed cameras)
	MaxViewers   int    // for the application to enforce; 0 is no limit
}

// Options tune a Hub. Zero values take the defaults.
type Options struct {
	Dial          Dialer        // default DialRTSP, DialSRT for srt:// URLs
	RetryDelay    time.Duration // pause before reconnecting, default 1s
	IdleTimeout   time.Duration // on-demand stop after no viewers, default 20s
	PacketTimeout time.Duration // reconnect after source silence, default 20s
	CodecTimeout  time.Duration // how long a viewer waits for codecs, default 10s
	QueueSize     int           // packets buffered per stream (GOP cache), default 1024
	// PrepushMaxAge: an always-on stream pre-pushes its GOP only while the
	// key frame is younger than this; an older GOP would be sent as a long
	// burst and keep the browser behind live. Default 3s, negative: no limit.
	PrepushMaxAge time.Duration
	// Logf receives connection events ("connecting", errors). Default
	// log.Printf; use func(string, ...any) {} to silence it.
	Logf func(format string, args ...any)
}

func (o *Options) defaults() {
	if o.Dial == nil {
		o.Dial = dialByScheme
	}
	if o.RetryDelay <= 0 {
		o.RetryDelay = time.Second
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 20 * time.Second
	}
	if o.PacketTimeout <= 0 {
		o.PacketTimeout = 20 * time.Second
	}
	if o.CodecTimeout <= 0 {
		o.CodecTimeout = 10 * time.Second
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 1024
	}
	if o.Logf == nil {
		o.Logf = log.Printf
	}
	if o.PrepushMaxAge == 0 {
		o.PrepushMaxAge = 3 * time.Second
	}
}

// Hub is the registry of streams. It is safe for concurrent use.
type Hub struct {
	ctx  context.Context
	opts Options

	mu      sync.Mutex
	streams map[string]*Stream
	wg      sync.WaitGroup
}

// NewHub creates a hub. Workers stop when ctx is cancelled.
func NewHub(ctx context.Context, opts Options) *Hub {
	opts.defaults()
	return &Hub{ctx: ctx, opts: opts, streams: map[string]*Stream{}}
}

// Add registers a stream. Always-on streams start connecting at once.
func (h *Hub) Add(name string, cfg Config) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.streams[name]; ok {
		return fmt.Errorf("stream %q already exists", name)
	}
	s := h.newStream(name, cfg, false)
	if !cfg.OnDemand {
		s.mu.Lock()
		s.start()
		s.mu.Unlock()
	}
	return nil
}

// Ephemeral returns the stream with this name, creating an on-demand stream
// for url if there is none. Such a stream is removed when its last viewer
// leaves, so arbitrary URLs do not pile up in memory.
func (h *Hub) Ephemeral(url string) *Stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.streams[url]; ok {
		return s
	}
	return h.newStream(url, Config{URL: url, OnDemand: true}, true)
}

func (h *Hub) newStream(name string, cfg Config, ephemeral bool) *Stream {
	s := &Stream{
		name:      name,
		cfg:       cfg,
		hub:       h,
		ephemeral: ephemeral,
		changed:   make(chan struct{}),
		viewers:   map[*Viewer]struct{}{},
		queue:     pubsub.NewQueue(),
	}
	// One GOP is enough to start a viewer at the newest key frame.
	s.queue.SetMaxGopCount(1)
	s.queue.SetMaxPackets(h.opts.QueueSize)
	h.streams[name] = s
	return s
}

// Get returns a stream by name.
func (h *Hub) Get(name string) (*Stream, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.streams[name]
	return s, ok
}

// Names returns the configured stream names, sorted. Ephemeral streams are
// not listed.
func (h *Hub) Names() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make([]string, 0, len(h.streams))
	for name, s := range h.streams {
		if !s.ephemeral {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Wait blocks until all workers have exited. Cancel the hub context first.
func (h *Hub) Wait() { h.wg.Wait() }

func (h *Hub) remove(s *Stream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s.mu.Lock()
	busy := s.running || len(s.viewers) > 0
	s.mu.Unlock()
	if !busy && h.streams[s.name] == s {
		delete(h.streams, s.name)
		s.queue.Close()
	}
}

// Stream is one source and its viewers.
type Stream struct {
	name      string
	cfg       Config
	hub       *Hub
	ephemeral bool

	mu         sync.Mutex
	running    bool
	codecs     []av.CodecData
	lastErr    error
	changed    chan struct{} // closed and replaced when codecs or lastErr change
	viewers    map[*Viewer]struct{}
	lastActive time.Time // last time somebody asked for the stream
	gen        uint64    // bumped when codecs change

	// queue fans packets out to viewers and keeps the packets since the
	// last key frame. Always-on streams pre-push that GOP to a new viewer
	// so the picture appears at once instead of after the next key frame.
	queue   *pubsub.Queue
	lastKey atomic.Int64 // wall clock of the newest key frame, Unix ns

	// Packet times continue across sessions so a reconnect does not make
	// them jump back. Only the worker goroutine uses these.
	timeOffset time.Duration
	lastTime   time.Duration
	haveTime   bool

	// source is the session the worker is reading. Nil when the stream
	// is not connected. Cleared before that session is closed.
	source Source
}

// Name returns the stream name.
func (s *Stream) Name() string { return s.name }

// OnDemand reports whether the stream connects only while it has viewers.
// Otherwise it is always connected and pre-pushes the last GOP.
func (s *Stream) OnDemand() bool { return s.cfg.OnDemand }

// MaxViewers is the configured viewer limit, 0 for none.
func (s *Stream) MaxViewers() int { return s.cfg.MaxViewers }

// prepush reports whether the stream caches the GOP for new viewers.
func (s *Stream) prepush() bool { return !s.cfg.OnDemand }

// Codecs starts an on-demand stream if needed and waits until its codecs
// can be used by a decoder (H.264 needs SPS and PPS, H.265 also VPS).
func (s *Stream) Codecs(ctx context.Context) ([]av.CodecData, error) {
	timeout := time.NewTimer(s.hub.opts.CodecTimeout)
	defer timeout.Stop()
	for {
		s.mu.Lock()
		s.lastActive = time.Now()
		s.start()
		codecs, lastErr, changed := s.codecs, s.lastErr, s.changed
		s.mu.Unlock()
		if Ready(codecs) {
			return codecs, nil
		}
		select {
		case <-changed:
		case <-timeout.C:
			if lastErr != nil {
				return nil, fmt.Errorf("%w: %w", ErrNotReady, lastErr)
			}
			return nil, ErrNotReady
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Ready reports whether codecs are complete enough to start a viewer.
func Ready(codecs []av.CodecData) bool {
	if len(codecs) == 0 {
		return false
	}
	for _, c := range codecs {
		if c == nil {
			return false
		}
		// SPS() returns a dummy byte when SPS is missing, so look at the
		// record itself.
		switch h := c.(type) {
		case h264parser.CodecData:
			if !haveSets(h.RecordInfo.SPS, h.RecordInfo.PPS) {
				return false
			}
		case h265parser.CodecData:
			if !haveSets(h.RecordInfo.VPS, h.RecordInfo.SPS, h.RecordInfo.PPS) {
				return false
			}
		}
	}
	return true
}

func haveSets(sets ...[][]byte) bool {
	for _, s := range sets {
		if len(s) == 0 || len(s[0]) == 0 {
			return false
		}
	}
	return true
}

// Subscribe adds a viewer. Video viewers start at the newest key frame
// of an always-on stream (pre-push), otherwise at the next key frame.
// Audio-only streams start at the next packet.
func (s *Stream) Subscribe() *Viewer {
	n := 0 // wait for the next key frame
	if s.prepush() {
		age := time.Since(time.Unix(0, s.lastKey.Load()))
		if limit := s.hub.opts.PrepushMaxAge; limit < 0 || age <= limit {
			n = 1
		}
	}
	v := &Viewer{
		stream: s,
		cursor: s.queue.DelayedGopCount(n),
		ch:     make(chan av.Packet, viewerBuffer),
		done:   make(chan struct{}),
	}
	s.mu.Lock()
	s.viewers[v] = struct{}{}
	s.lastActive = time.Now()
	s.start()
	s.mu.Unlock()
	go v.pump()
	return v
}

// Viewers returns the number of viewers.
func (s *Stream) Viewers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.viewers)
}

// Running reports whether a worker is connected or connecting.
func (s *Stream) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// bitrater is a Source that reports its session bitrate. SRT and the
// test fake do not implement it.
type bitrater interface {
	Bitrate() int64
}

// Bitrate returns the connected source's average RTP payload rate in
// bits per second. Counted bytes are the RTP payload after the header,
// CSRC, extension, and padding are removed, over a 60-second window.
// The result is 0 before the first payload byte, when no time has
// passed since that byte, when the stream is not connected, or when
// the source does not report a bitrate. Until 60 seconds have passed
// since the first byte of the current window, the result is those bits
// divided by the elapsed time, and that divisor is at least one second.
// After that it is the bytes of age 0 through 59 seconds times 8,
// divided by 60. Bitrate may run while the session reads. A new dial
// starts a new window, and a codec change keeps the current one.
func (s *Stream) Bitrate() int64 {
	s.mu.Lock()
	src := s.source
	s.mu.Unlock()
	b, ok := src.(bitrater)
	if !ok {
		return 0
	}
	return b.Bitrate()
}

// start launches the worker. Caller holds s.mu.
func (s *Stream) start() {
	if s.running || s.hub.ctx.Err() != nil {
		return
	}
	s.running = true
	s.hub.wg.Add(1)
	go s.run()
}

func (s *Stream) run() {
	defer s.hub.wg.Done()
	ctx := s.hub.ctx
	for {
		s.hub.opts.Logf("stream %q: connecting", s.name)
		err := s.session(ctx)
		if ctx.Err() != nil {
			s.stop()
			return
		}
		if errors.Is(err, ErrNoViewers) {
			s.hub.opts.Logf("stream %q: stopped, no viewers", s.name)
		} else {
			s.hub.opts.Logf("stream %q: %v", s.name, err)
			s.setError(err)
		}
		if s.cfg.OnDemand && s.idle() {
			s.stop()
			return
		}
		select {
		case <-ctx.Done():
			s.stop()
			return
		case <-time.After(s.hub.opts.RetryDelay):
		}
	}
}

// stop marks the worker as finished. A viewer that arrives in the meantime
// restarts it.
func (s *Stream) stop() {
	s.mu.Lock()
	s.running = false
	s.codecs = nil
	s.queue.WriteHeader(nil) // forget the old session's GOP
	s.notify()
	restart := len(s.viewers) > 0 && s.hub.ctx.Err() == nil
	if restart {
		s.start()
	}
	s.mu.Unlock()
	if !restart && s.ephemeral {
		s.hub.remove(s)
	}
}

func (s *Stream) session(ctx context.Context) error {
	src, err := s.hub.opts.Dial(s.cfg)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.source = src
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.source == src {
			s.source = nil
		}
		s.mu.Unlock()
		src.Close()
	}()
	// The new session's clock starts at 0; continue one frame after the
	// last packet of the previous one.
	if s.haveTime {
		s.timeOffset = s.lastTime + 40*time.Millisecond
	}
	s.setCodecs(src.Codecs())

	silence := time.NewTimer(s.hub.opts.PacketTimeout)
	defer silence.Stop()
	idle := time.NewTicker(s.hub.opts.IdleTimeout / 4)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idle.C:
			if s.cfg.OnDemand && s.idle() {
				return ErrNoViewers
			}
		case <-silence.C:
			return ErrNoPackets
		case sig, ok := <-src.Signals():
			if !ok || sig == SignalStop {
				return ErrDisconnected
			}
			if sig == SignalCodecUpdate {
				s.setCodecs(src.Codecs())
			}
		case pkt, ok := <-src.Packets():
			if !ok {
				return ErrDisconnected
			}
			if pkt == nil {
				continue
			}
			// Any packet proves the source is alive. Waiting for key frames
			// here killed cameras with a long GOP.
			silence.Reset(s.hub.opts.PacketTimeout)
			p := *pkt
			p.Time += s.timeOffset
			if !s.haveTime || p.Time > s.lastTime {
				s.lastTime, s.haveTime = p.Time, true
			}
			s.broadcast(p)
		}
	}
}

// idle reports whether an on-demand stream has had no viewers for
// IdleTimeout.
func (s *Stream) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.viewers) == 0 && time.Since(s.lastActive) >= s.hub.opts.IdleTimeout
}

func (s *Stream) setCodecs(codecs []av.CodecData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codecs = slices.Clone(codecs)
	s.gen++
	// Packets of the old codecs must not reach new viewers; live viewers
	// continue at the next key frame.
	s.queue.WriteHeader(s.codecs)
	if Ready(codecs) {
		s.lastErr = nil
	}
	s.notify()
}

func (s *Stream) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err
	s.notify()
}

// notify wakes everybody waiting in Codecs. Caller holds s.mu.
func (s *Stream) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// broadcast hands a packet to every viewer through the queue. It never
// blocks: a viewer that falls a GOP behind skips to the newest key frame,
// so it never decodes a broken picture.
func (s *Stream) broadcast(pkt av.Packet) {
	if pkt.IsKeyFrame {
		s.lastKey.Store(time.Now().UnixNano())
	}
	s.queue.WritePacket(pkt)
}

// viewerBuffer is the channel between a viewer's queue cursor and its
// reader. The queue itself holds the backlog.
const viewerBuffer = 32

// Viewer receives the packets of one stream.
type Viewer struct {
	stream *Stream
	cursor *pubsub.QueueCursor
	ch     chan av.Packet
	done   chan struct{}
	once   sync.Once
}

// pump copies packets from the queue cursor to the channel. While the
// reader is slow it blocks and the cursor falls behind, which the queue
// resolves by skipping to a key frame.
func (v *Viewer) pump() {
	for {
		pkt, err := v.cursor.ReadPacket()
		if err != nil {
			return
		}
		select {
		case v.ch <- pkt:
		case <-v.done:
			return
		}
	}
}

// Packets returns the packet channel. It is never closed; stop with Close.
func (v *Viewer) Packets() <-chan av.Packet { return v.ch }

// Codecs returns the stream's current codecs and a generation number that
// changes whenever they do, e.g. after the camera sent new SPS/PPS.
func (v *Viewer) Codecs() ([]av.CodecData, uint64) {
	s := v.stream
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codecs, s.gen
}

// Close removes the viewer from its stream. It is idempotent.
func (v *Viewer) Close() {
	v.once.Do(func() {
		close(v.done)
		v.cursor.Close()
		s := v.stream
		s.mu.Lock()
		delete(s.viewers, v)
		s.lastActive = time.Now()
		s.mu.Unlock()
	})
}
