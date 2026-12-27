package rtsp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

// ErrTracksChanged indicates that the selected tracks no longer match the
// original decoder configuration or order. Open a new demuxer to accept them.
var ErrTracksChanged = errors.New("rtsp: selected tracks changed")

// ReconnectOptions applies to every attempt. Nonpositive limits use defaults.
type ReconnectOptions struct {
	MaxRetries   int           // additional attempts per outage, default 5
	InitialDelay time.Duration // default 250 ms
	MaxDelay     time.Duration // default 5 s
	Timeout      time.Duration // dial, TLS and socket I/O, default 10 s
	TLSConfig    *tls.Config
	Headers      []string
	TransportUDP bool
	SyncAV       bool // Enable Client.SyncAV independently for each new connection.
	DisableAudio bool
	KeepAlive    time.Duration
	// SelectTracks runs on each fresh DESCRIBE. Return SDP indexes in stable
	// output order. Nil uses SetupAll's selection, including DisableAudio.
	// A custom selection supersedes DisableAudio. Errors are terminal.
	// The callback must return promptly and must not call reader methods.
	SelectTracks func([]sdp.Media) ([]int, error)
}

// ReconnectReader implements av.DemuxCloser. Close or cancel the parent
// context to interrupt a blocked operation. Terminal errors are sticky.
type ReconnectReader struct {
	mp2tDecodeTime bool

	ctx        context.Context
	cancel     context.CancelFunc
	closed     chan struct{}
	closeErr   error
	uri        string
	opts       ReconnectOptions
	mu         sync.Mutex
	client     *Client
	active     atomic.Pointer[snapshotStore]
	terminal   error
	retries    int
	delay      time.Duration
	codecs     []av.CodecData
	controls   []string
	waiting    []bool
	started    bool
	base, next time.Duration
	firstSync  bool
}

var _ av.DemuxCloser = (*ReconnectReader)(nil)

// NewReconnect opts into reconnecting on transport failures. The first
// Streams or ReadPacket opens the session. Call Close when finished.
func NewReconnect(parent context.Context, uri string, o ReconnectOptions) *ReconnectReader {
	if o.MaxRetries <= 0 {
		o.MaxRetries = 5
	}
	if o.InitialDelay <= 0 {
		o.InitialDelay = 250 * time.Millisecond
	}
	if o.MaxDelay <= 0 {
		o.MaxDelay = 5 * time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	o.InitialDelay = min(o.InitialDelay, o.MaxDelay)
	o.Headers = slices.Clone(o.Headers)
	if o.TLSConfig != nil {
		o.TLSConfig = o.TLSConfig.Clone()
	}
	ctx, cancel := context.WithCancel(parent)
	r := &ReconnectReader{ctx: ctx, cancel: cancel, closed: make(chan struct{}), uri: uri, opts: o, delay: o.InitialDelay}
	context.AfterFunc(ctx, func() {
		r.mu.Lock()
		r.disconnect()
		r.mu.Unlock()
		close(r.closed)
	})
	return r
}

// Close cancels pending retries and waits for session cleanup.
// It reports an interrupted partial OPTIONS write that prevented TEARDOWN.
func (r *ReconnectReader) Close() error {
	r.cancel()
	<-r.closed
	return r.closeErr
}

// The reader or the cancellation callback can reach cleanup first.
// Both hold mu. Keep the first shutdown result for all Close callers.
func (r *ReconnectReader) disconnect() {
	c := r.client
	if c == nil {
		return
	}
	r.active.Store(nil)
	err := c.Close()
	r.client = nil
	if r.ctx.Err() != nil {
		if partial := c.conn.partialOptionsError(); partial != nil {
			r.closeErr = partial
		} else if !errors.Is(err, net.ErrClosed) {
			r.closeErr = err
		}
	}
}

// Streams returns the decoder configuration in packet index order.
func (r *ReconnectReader) Streams() ([]av.CodecData, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.run(false); err != nil {
		return nil, err
	}
	return slices.Clone(r.codecs), nil
}

// ReadPacket starts each video track at a keyframe and suppresses audio
// until the first video keyframe. Audio-only sessions start immediately.
// Each new session shares an offset beyond the previous high-water mark,
// preserving relative RTP times (including B-frame reordering).
func (r *ReconnectReader) ReadPacket() (av.Packet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run(true)
}

func (r *ReconnectReader) run(read bool) (av.Packet, error) {
	for {
		if err := r.ctx.Err(); err != nil {
			return av.Packet{}, err
		}
		if r.terminal != nil {
			return av.Packet{}, r.terminal
		}
		var err error
		if r.client == nil {
			err = r.open()
		}
		if err == nil {
			if !read {
				return av.Packet{}, r.ctx.Err()
			}
			var p av.Packet
			p, err = r.client.ReadPacket()
			if err == nil {
				if !r.accept(p) {
					continue
				}
				// An SR can put the first accepted frame before the local
				// origin. Shift the entire replacement session only once.
				if r.firstSync {
					r.base -= min(p.Time, 0)
					r.firstSync = false
				}
				p.Time += r.base
				r.next = max(r.next, p.Time+time.Millisecond)
				r.retries, r.delay = 0, r.opts.InitialDelay
				if e := r.ctx.Err(); e != nil {
					return av.Packet{}, e
				}
				return p, nil
			}
		}
		r.disconnect()
		if e := r.ctx.Err(); e != nil {
			return av.Packet{}, e
		}
		if !retryTransport(err) || r.retries >= r.opts.MaxRetries {
			r.terminal = err
			return av.Packet{}, err
		}
		r.retries++
		r.waitRetry()
	}
}

func (r *ReconnectReader) accept(p av.Packet) bool {
	if r.waiting[p.Idx] {
		if !p.IsKeyFrame {
			return false
		}
		r.waiting[p.Idx] = false
		r.started = true
	}
	return r.started
}

func (r *ReconnectReader) waitRetry() {
	timer := time.NewTimer(r.delay)
	defer timer.Stop()
	select {
	case <-r.ctx.Done():
	case <-timer.C:
		// Saturate before adding so even large duration limits cannot overflow.
		r.delay += min(r.delay, r.opts.MaxDelay-r.delay)
	}
}

func retryTransport(err error) bool {
	var op *net.OpError
	var timeout udpTimeout
	var addr *net.AddrError
	var dns *net.DNSError
	if errors.As(err, &addr) || errors.As(err, &dns) && dns.IsNotFound {
		return false
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &op) || errors.As(err, &timeout)
}

// EnableMP2TDecodeTime enables Client.MP2TDecodeTime on each connection.
// Call before the first Streams or ReadPacket.
func (r *ReconnectReader) EnableMP2TDecodeTime() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mp2tDecodeTime = true
}

func (r *ReconnectReader) open() error {
	o := r.opts
	c, err := dialContext(r.ctx, r.uri, o.Timeout, o.TLSConfig)
	if err != nil {
		return err
	}
	r.client = c
	c.reconnect = true
	c.MP2TDecodeTime = r.mp2tDecodeTime
	c.SyncAV = o.SyncAV
	c.RtspTimeout, c.RtpKeepAliveTimeout = o.Timeout, o.KeepAlive
	c.TransportUDP, c.DisableAudio, c.Headers = o.TransportUDP, o.DisableAudio, o.Headers
	if err = c.Options(); err != nil {
		return err
	}
	media, err := c.Describe()
	if err != nil {
		return err
	}
	idx := c.setupIndexes()
	if o.SelectTracks != nil {
		idx, err = o.SelectTracks(media)
		if err != nil {
			return fmt.Errorf("rtsp: track selection: %v", err)
		}
		idx = slices.Clone(idx)
	}
	if r.codecs != nil && len(idx) != len(r.codecs) {
		return ErrTracksChanged
	}
	if len(idx) == 0 || len(idx) > 128 {
		return fmt.Errorf("rtsp: invalid selected track count %d", len(idx))
	}
	seen := make(map[int]bool)
	controls := make([]string, len(idx))
	for i, j := range idx {
		if j < 0 || j >= len(media) || seen[j] || c.streams[j].unsupported {
			return fmt.Errorf("rtsp: invalid selected track %d", j)
		}
		seen[j] = true
		controls[i] = c.streams[j].Sdp.Control
	}
	if r.codecs != nil && !slices.Equal(controls, r.controls) {
		return ErrTracksChanged
	}
	if err = c.Setup(idx); err != nil {
		return err
	}
	codecs, err := c.Streams()
	if err != nil {
		return err
	}
	if r.codecs != nil && !reflect.DeepEqual(codecs, r.codecs) {
		return ErrTracksChanged
	}
	r.codecs, r.controls = codecs, controls
	r.waiting = make([]bool, len(codecs))
	r.started = true
	for i, codec := range codecs {
		if codec.Type().IsVideo() {
			r.waiting[i], r.started = true, false
		}
	}
	r.active.Store(c.snapshots)
	r.base = r.next
	r.firstSync = o.SyncAV && r.next > 0
	return nil
}
