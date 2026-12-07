// Package hls packages a live stream as HLS with fragmented MP4 (CMAF)
// segments, and optionally as Low-Latency HLS with partial segments and
// blocking playlist reloads.
//
// A Muxer takes packets of one stream (one video track, at most one audio
// track) and serves the playlist and media over HTTP:
//
//	m, _ := hls.NewMuxer(codecs, hls.Options{PartDuration: 200 * time.Millisecond})
//	go func() {
//		for pkt := range packets {
//			m.WritePacket(pkt)
//		}
//		m.Close()
//	}()
//	http.Handle("/cam/", http.StripPrefix("/cam/", m))
//
// The player loads /cam/index.m3u8. Segments end at the first video key
// frame after Options.SegmentDuration, so every segment starts with a key
// frame. Codecs: H.264, H.265, AAC, Opus (whatever format/fmp4 writes).
package hls

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/opusparser"
	"github.com/deepch/vdk/format/fmp4"
)

// Options tune a Muxer. Zero values take the defaults.
type Options struct {
	// SegmentDuration is the minimum segment length; a segment ends at
	// the first video key frame after it. Default 2s.
	SegmentDuration time.Duration
	// PartDuration enables LL-HLS: parts of at most this length are
	// published while the segment grows. 0 is plain HLS.
	PartDuration time.Duration
	// Segments is the number of complete segments in the playlist.
	// Default 6 (3 with parts).
	Segments int
	// Now returns the wall clock for EXT-X-PROGRAM-DATE-TIME (tests).
	Now func() time.Time
}

// Errors.
var (
	ErrNoVideo = errors.New("hls: no video track")
	ErrClosed  = errors.New("hls: muxer closed")
)

type part struct {
	data        []byte
	dur         time.Duration
	independent bool
}

type segment struct {
	msn   int
	start time.Time // wall clock of the first frame
	parts []part
	dur   time.Duration
	done  bool
}

func (s *segment) bytes() []byte {
	n := 0
	for _, p := range s.parts {
		n += len(p.data)
	}
	b := make([]byte, 0, n)
	for _, p := range s.parts {
		b = append(b, p.data...)
	}
	return b
}

// Muxer is a live HLS packager. WritePacket is called from one goroutine;
// ServeHTTP from any number.
type Muxer struct {
	opts   Options
	frag   *fmp4.MovieFragmenter
	init   []byte
	codecs string
	idx    map[int8]int8 // source track -> fMP4 track
	video  int8          // source index of the video track

	// writer state
	started   bool
	base      time.Duration
	last      map[int8]time.Duration
	partStart time.Duration
	partKey   bool // the open part starts with a key frame
	partEmpty bool // no video in the open part yet
	prevVideo time.Duration
	haveVideo bool

	mu      sync.Mutex
	segs    []*segment // oldest first; the last one may be open
	nextMSN int
	target  time.Duration // EXT-X-TARGETDURATION, only grows
	changed chan struct{} // closed on every change
	closed  bool
}

// NewMuxer creates a muxer for the codecs of a stream. Tracks the fMP4
// writer cannot handle are skipped, as is every audio track after the
// first; a stream without a supported video track is an error.
func NewMuxer(codecs []av.CodecData, opts Options) (*Muxer, error) {
	if opts.SegmentDuration <= 0 {
		opts.SegmentDuration = 2 * time.Second
	}
	if opts.Segments <= 0 {
		opts.Segments = 6
		if opts.PartDuration > 0 {
			opts.Segments = 3
		}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := &Muxer{opts: opts, idx: map[int8]int8{}, last: map[int8]time.Duration{}, video: -1, changed: make(chan struct{})}
	var sub []av.CodecData
	var tags []string
	audio := false
	for i, c := range codecs {
		if c == nil {
			continue
		}
		// The RTSP client describes Opus with codec.AudioCodecData; the
		// fMP4 writer wants opusparser's.
		if a, ok := c.(av.AudioCodecData); ok && c.Type() == av.OPUS {
			if _, isParser := c.(*opusparser.CodecData); !isParser {
				c = opusparser.NewCodecData(a.ChannelLayout().Count())
			}
		}
		if c.Type().IsVideo() {
			if m.video >= 0 {
				continue
			}
		} else if audio {
			continue
		}
		if t := c.Type(); t == av.PCM_ALAW || t == av.PCM_MULAW {
			// fMP4 can carry G.711, but HLS players do not take it
			// (hls.js needs MSE support, Apple's HLS spec does not list
			// it): the stream would fail instead of playing silent.
			continue
		}
		if _, err := fmp4.NewTrack(c); err != nil {
			continue // not supported by fMP4
		}
		if c.Type().IsVideo() {
			m.video = int8(i)
		} else {
			audio = true
		}
		m.idx[int8(i)] = int8(len(sub))
		sub = append(sub, c)
		if c.Type() == av.OPUS {
			tags = append(tags, "opus")
		} else if t, ok := c.(interface{ Tag() string }); ok {
			tags = append(tags, t.Tag())
		}
	}
	if m.video < 0 {
		return nil, ErrNoVideo
	}
	var err error
	if m.frag, err = fmp4.NewMovie(sub); err != nil {
		return nil, err
	}
	_, _, m.init = m.frag.MovieHeader()
	m.codecs = strings.Join(tags, ",")
	return m, nil
}

// Codecs returns the RFC 6381 codecs of the muxed tracks, for a master
// playlist's CODECS attribute or MediaSource.isTypeSupported.
func (m *Muxer) Codecs() string { return m.codecs }

// Init returns the init segment.
func (m *Muxer) Init() []byte { return m.init }

// WritePacket adds a packet. Packets before the first video key frame and
// packets whose time does not increase on their track are dropped.
func (m *Muxer) WritePacket(pkt av.Packet) error {
	n, ok := m.idx[pkt.Idx]
	if !ok {
		return nil
	}
	isVideo := pkt.Idx == m.video
	if !m.started {
		if !isVideo || !pkt.IsKeyFrame {
			return nil
		}
		m.started, m.base, m.partStart = true, pkt.Time, 0
	}
	pkt.Time -= m.base
	if t, seen := m.last[pkt.Idx]; pkt.Time < 0 || (seen && pkt.Time <= t) {
		return nil
	}
	m.last[pkt.Idx] = pkt.Time
	pkt.Idx = n

	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}

	if !isVideo {
		return m.frag.WritePacket(pkt)
	}
	fd := pkt.Time - m.prevVideo // estimated frame duration
	if !m.haveVideo || fd <= 0 {
		fd = 40 * time.Millisecond
	}
	const (
		none = iota
		endPart
		endSegment
	)
	cut := none
	switch {
	case !m.haveVideo:
		m.openSegment()
	case pkt.IsKeyFrame && m.openDuration()+(pkt.Time-m.partStart) >= m.opts.SegmentDuration:
		cut = endSegment // the next segment starts with this key frame
	case m.opts.PartDuration > 0 && pkt.Time+fd-m.partStart > m.opts.PartDuration && pkt.Time > m.partStart:
		cut = endPart // one more frame would make the part longer than the target
	}
	// The fragmenter keeps the newest packet back, so writing this frame
	// first makes the cut fall right before it.
	if err := m.frag.WritePacket(pkt); err != nil {
		return err
	}
	if cut != none {
		if err := m.flush(pkt.Time, cut == endSegment); err != nil {
			return err
		}
	}
	m.prevVideo, m.haveVideo = pkt.Time, true
	if m.partEmpty {
		m.partKey, m.partEmpty = pkt.IsKeyFrame, false
	}
	return nil
}

// openDuration is the length of the parts already in the open segment.
func (m *Muxer) openDuration() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.segs) == 0 {
		return 0
	}
	return m.segs[len(m.segs)-1].dur
}

func (m *Muxer) openSegment() {
	m.partEmpty = true
	m.mu.Lock()
	defer m.mu.Unlock()
	m.segs = append(m.segs, &segment{msn: m.nextMSN, start: m.opts.Now()})
	m.nextMSN++
	m.notify()
}

// flush turns everything queued before the packet at time `at` into a
// part of the open segment; endSegment also closes the segment and opens
// the next one.
func (m *Muxer) flush(at time.Duration, endSegment bool) error {
	f, err := m.frag.Fragment()
	if err != nil {
		return err
	}
	dur := at - m.partStart
	m.partStart = at
	independent := m.partKey
	m.partEmpty = true
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.segs[len(m.segs)-1]
	if len(f.Bytes) > 0 {
		cur.parts = append(cur.parts, part{data: f.Bytes, dur: dur, independent: independent})
		cur.dur += dur
	}
	if endSegment {
		cur.done = true
		if t := time.Duration(math.Ceil(cur.dur.Seconds())) * time.Second; t > m.target {
			m.target = t
		}
		m.segs = append(m.segs, &segment{msn: m.nextMSN, start: m.opts.Now()})
		m.nextMSN++
		// keep the playlist window plus two segments for late downloads
		if extra := len(m.segs) - 1 - m.opts.Segments - 2; extra > 0 {
			m.segs = m.segs[extra:]
		}
	}
	m.notify()
	return nil
}

// notify wakes blocked requests. Caller holds m.mu.
func (m *Muxer) notify() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// Close ends the stream: blocked requests return and new ones get 404.
func (m *Muxer) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.closed = true
		m.notify()
	}
}

// targetDuration is EXT-X-TARGETDURATION. Caller holds m.mu.
func (m *Muxer) targetDuration() time.Duration {
	t := m.target
	if min := time.Duration(math.Ceil(m.opts.SegmentDuration.Seconds())) * time.Second; t < min {
		t = min
	}
	return t
}

// window returns the segments shown in the playlist. Caller holds m.mu.
func (m *Muxer) window() []*segment {
	var done []*segment
	for _, s := range m.segs {
		if s.done {
			done = append(done, s)
		}
	}
	if len(done) > m.opts.Segments {
		done = done[len(done)-m.opts.Segments:]
	}
	out := done
	if m.opts.PartDuration > 0 && len(m.segs) > 0 && !m.segs[len(m.segs)-1].done {
		out = append(out, m.segs[len(m.segs)-1])
	}
	return out
}

func secs(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 5, 64)
}

// Playlist returns the media playlist. Caller holds m.mu.
func (m *Muxer) playlist() string {
	segs := m.window()
	var b strings.Builder
	ll := m.opts.PartDuration > 0
	b.WriteString("#EXTM3U\n")
	if ll {
		b.WriteString("#EXT-X-VERSION:9\n")
	} else {
		b.WriteString("#EXT-X-VERSION:7\n")
	}
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", int(m.targetDuration().Seconds()))
	msn := 0
	if len(segs) > 0 {
		msn = segs[0].msn
	}
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", msn)
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	if ll {
		fmt.Fprintf(&b, "#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=%s\n", secs(3*m.opts.PartDuration))
		fmt.Fprintf(&b, "#EXT-X-PART-INF:PART-TARGET=%s\n", secs(m.opts.PartDuration))
	}
	b.WriteString("#EXT-X-MAP:URI=\"init.mp4\"\n")
	for i, s := range segs {
		fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", s.start.UTC().Format("2006-01-02T15:04:05.000Z"))
		// parts of the last segments only: players need them near the edge
		if ll && i >= len(segs)-3 {
			for j, p := range s.parts {
				ind := ""
				if p.independent {
					ind = ",INDEPENDENT=YES"
				}
				fmt.Fprintf(&b, "#EXT-X-PART:DURATION=%s%s,URI=\"part/%d.%d.m4s\"\n", secs(p.dur), ind, s.msn, j)
			}
		}
		if s.done {
			fmt.Fprintf(&b, "#EXTINF:%s,\nseg/%d.m4s\n", secs(s.dur), s.msn)
		} else {
			fmt.Fprintf(&b, "#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"part/%d.%d.m4s\"\n", s.msn, len(s.parts))
		}
	}
	return b.String()
}

// has reports whether segment msn (part >= 0: that part of it) exists
// yet. Caller holds m.mu.
func (m *Muxer) has(msn, part int) bool {
	for _, s := range m.segs {
		if s.msn != msn {
			continue
		}
		if part < 0 {
			return s.done
		}
		return part < len(s.parts)
	}
	return msn < m.nextMSN-1 || (len(m.segs) > 0 && msn < m.segs[0].msn)
}

// wait blocks until cond holds, the muxer closes or the timeout passes.
func (m *Muxer) wait(r *http.Request, timeout time.Duration, cond func() bool) (ok bool) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return false
		}
		if cond() {
			return true // with m.mu held
		}
		ch := m.changed
		m.mu.Unlock()
		select {
		case <-ch:
		case <-t.C:
			return false
		case <-r.Context().Done():
			return false
		}
	}
}

// ServeHTTP serves index.m3u8, init.mp4, seg/{msn}.m4s and
// part/{msn}.{part}.m4s relative to the handler's path (use
// http.StripPrefix).
func (m *Muxer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	switch {
	case path == "index.m3u8":
		m.servePlaylist(w, r)
	case path == "init.mp4":
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "max-age=3600")
		w.Write(m.init)
	case strings.HasPrefix(path, "seg/") && strings.HasSuffix(path, ".m4s"):
		msn, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "seg/"), ".m4s"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		m.serveMedia(w, r, msn, -1)
	case strings.HasPrefix(path, "part/") && strings.HasSuffix(path, ".m4s"):
		a, b, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(path, "part/"), ".m4s"), ".")
		msn, err1 := strconv.Atoi(a)
		p, err2 := strconv.Atoi(b)
		if !ok || err1 != nil || err2 != nil || p < 0 {
			http.NotFound(w, r)
			return
		}
		m.serveMedia(w, r, msn, p)
	default:
		http.NotFound(w, r)
	}
}

func (m *Muxer) servePlaylist(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	msn, part := -1, -1
	if v := q.Get("_HLS_msn"); v != "" && m.opts.PartDuration > 0 {
		var err error
		if msn, err = strconv.Atoi(v); err != nil || msn < 0 {
			http.Error(w, "bad _HLS_msn", http.StatusBadRequest)
			return
		}
		if v := q.Get("_HLS_part"); v != "" {
			if part, err = strconv.Atoi(v); err != nil || part < 0 {
				http.Error(w, "bad _HLS_part", http.StatusBadRequest)
				return
			}
		}
		m.mu.Lock()
		tooFar := msn > m.nextMSN+2
		m.mu.Unlock()
		if tooFar {
			http.Error(w, "_HLS_msn is too far in the future", http.StatusBadRequest)
			return
		}
	}
	// Without a blocking request wait for the first complete segment (or
	// part), so a player never sees an empty playlist.
	ready := func() bool {
		if msn >= 0 {
			if part >= 0 {
				return m.has(msn, part)
			}
			return m.has(msn, -1)
		}
		for _, s := range m.segs {
			if s.done || (m.opts.PartDuration > 0 && len(s.parts) > 0) {
				return true
			}
		}
		return false
	}
	m.mu.Lock()
	timeout := 3 * m.targetDuration()
	m.mu.Unlock()
	if !m.wait(r, timeout, ready) {
		http.Error(w, "playlist not ready", http.StatusServiceUnavailable)
		return
	}
	body := m.playlist()
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write([]byte(body))
}

// serveMedia sends a segment (part < 0) or a part. A request for the
// part in the preload hint, or for the open segment, waits for it.
func (m *Muxer) serveMedia(w http.ResponseWriter, r *http.Request, msn, part int) {
	var data []byte
	found := false
	m.mu.Lock()
	timeout := 3 * m.targetDuration()
	m.mu.Unlock()
	ok := m.wait(r, timeout, func() bool {
		for _, s := range m.segs {
			if s.msn != msn {
				continue
			}
			switch {
			case part < 0 && s.done:
				data, found = s.bytes(), true
				return true
			case part >= 0 && part < len(s.parts):
				data, found = s.parts[part].data, true
				return true
			case part >= 0 && s.done:
				return true // no such part
			case part > len(s.parts):
				return true // further than the preload hint
			}
			return false // not ready yet
		}
		// gone, or not started: only the next segments are worth waiting for
		return msn < m.nextMSN || msn > m.nextMSN+1
	})
	if ok {
		m.mu.Unlock()
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "max-age=60")
	w.Write(data)
}
