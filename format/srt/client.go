// Package srt reads MPEG-TS over SRT (Secure Reliable Transport) and
// delivers it as av.Packet, with the same shape as format/rtspv2: Dial
// with options, packets on OutgoingPacketQueue, codec changes and the end
// of the stream on Signals.
//
// The SRT transport is github.com/datarhei/gosrt (pure Go, no cgo). The
// transport stream is demuxed with format/ts: H.264 and H.265 video, AAC
// (ADTS) audio.
//
//	client, err := srt.Dial(srt.SRTClientOptions{
//		URL:              "srt://127.0.0.1:9000?streamid=read:cam1&latency=200",
//		DialTimeout:      3 * time.Second,
//		ReadWriteTimeout: 5 * time.Second,
//	})
//	if err != nil { ... }
//	defer client.Close()
//	codecs := client.CodecData
//	for {
//		select {
//		case signal := <-client.Signals:
//			switch signal {
//			case srt.SignalCodecUpdate:
//				codecs, _ = client.Streams()
//			case srt.SignalStreamRTPStop:
//				return
//			}
//		case pkt := <-client.OutgoingPacketQueue:
//			// pkt.Idx indexes codecs
//		}
//	}
//
// The URL takes the query keys of srt-live-transmit as gosrt reads them:
// streamid, passphrase, pbkeylen, latency (ms), conntimeo (ms) and so on.
// mode=caller (the default) connects to host:port; mode=listener listens on
// host:port and takes the first caller that matches streamid (when set) and
// passphrase, for example ffmpeg or OBS publishing to this process. A
// caller with another stream id is rejected with REJX_NOTFOUND, a missing
// or unexpected encryption with REJ_UNSECURE, a wrong passphrase with
// REJ_BADSECRET. DialContext bounds the handshake, the wait for a caller
// and the probe with a context.
//
// The signal values follow rtspv2, not av/relay; relay.DialSRT is a ready
// relay.Source for SRT, and the relay Hub dials srt:// URLs with it.
//
// Errors never contain the passphrase; RedactURL hides it for logs.
package srt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	gosrt "github.com/datarhei/gosrt"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/ts"
	"github.com/deepch/vdk/format/ts/tsio"
)

// Signals, the same values as rtspv2.
const (
	// SignalStreamRTPStop: the stream ended (peer closed, no data for
	// ReadWriteTimeout, or Close). No more packets follow.
	SignalStreamRTPStop = iota
	// SignalCodecUpdate: the codec data of a stream changed in band (new
	// SPS/PPS/VPS). Read the new set with Streams.
	SignalCodecUpdate
)

// Connection modes, the mode= key of the URL.
const (
	ModeCaller   = "caller"
	ModeListener = "listener"
)

const tsPacketSize = 188

var (
	// ErrNoStreams is returned by Dial when the transport stream carried
	// no supported stream with complete codec data within ReadWriteTimeout.
	ErrNoStreams = errors.New("srt: no supported stream in the transport stream")
	// ErrClosed is returned by ReadPacket after Close or the end of the
	// stream.
	ErrClosed = errors.New("srt: closed")
)

// SRTClientOptions mirrors rtspv2.RTSPClientOptions.
type SRTClientOptions struct {
	Debug bool
	// URL is srt://host:port?streamid=...&passphrase=...&latency=...&mode=...
	URL string
	// DialTimeout bounds the SRT handshake in caller mode (unless the URL
	// sets conntimeo) and the wait for a caller in listener mode. Zero:
	// gosrt's default handshake timeout, and no limit for a listener.
	DialTimeout time.Duration
	// ReadWriteTimeout ends the stream when no data arrives for that long,
	// and bounds the wait for codec data in Dial. Zero means 10 seconds.
	ReadWriteTimeout time.Duration
	DisableAudio     bool
}

// SRTClient is one SRT connection carrying MPEG-TS, demuxed into packets.
// It follows rtspv2.RTSPClient: read OutgoingPacketQueue and Signals, or
// use ReadPacket and Streams as an av.Demuxer, not both.
type SRTClient struct {
	// Signals carries SignalCodecUpdate and SignalStreamRTPStop. A
	// SignalCodecUpdate is sent before the first packet of the new codec
	// data is queued. A reader that checks Signals (without blocking)
	// after taking a packet and before using it never sees a packet of
	// the new codec data before the signal; it may see the signal a few
	// packets early.
	Signals chan int
	// OutgoingPacketQueue carries the demuxed packets. Video packets hold
	// one access unit in AVCC form (4-byte lengths) without parameter
	// sets or AUD; audio packets hold one raw AAC frame. Time is the DTS
	// relative to the first packet.
	OutgoingPacketQueue chan *av.Packet
	// CodecData is the codec data at Dial time, video first. After a
	// SignalCodecUpdate read the current set with Streams.
	CodecData []av.CodecData
	// StreamID is the SRT stream id of the connection.
	StreamID string

	options  SRTClientOptions
	conn     gosrt.Conn
	listener gosrt.Listener
	demuxer  *ts.Demuxer
	pending  []byte

	mu      sync.Mutex
	video   *track
	audio   *track
	ready   bool
	readyCh chan struct{}
	waiting []*av.Packet
	codecs  []av.CodecData
	// probeCodecs is codecs when the probe ended, for CodecData.
	probeCodecs []av.CodecData
	base        time.Duration
	baseSet     bool
	readErr     error
	timedOut    bool

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
	watchdog  *time.Timer
}

type track struct {
	tsIdx  int8
	typ    av.CodecType
	idx    int8
	codec  av.CodecData
	vps    []byte
	sps    []byte
	pps    []byte
	last   time.Duration
	offset time.Duration
	seen   bool
}

// PTS and DTS are 33-bit counts of a 90 kHz clock.
const ptsWrap = time.Duration(1<<33) * time.Second / 90000

// Dial connects to (or, with mode=listener, waits for) an SRT peer, reads
// the transport stream until the codec data of its streams is known and
// starts delivering packets. It is DialContext with context.Background.
func Dial(options SRTClientOptions) (*SRTClient, error) {
	return DialContext(context.Background(), options)
}

// DialContext is Dial bounded by ctx: cancelling ctx before Dial returns
// aborts the handshake, the wait for a caller (closing the listener and
// freeing the port) and the wait for codec data. Once Dial has returned,
// ctx no longer matters; use Close.
//
// Errors never carry the passphrase: URLs in them go through RedactURL.
func DialContext(ctx context.Context, options SRTClientOptions) (*SRTClient, error) {
	client, err := dialContext(ctx, options)
	if err != nil {
		return nil, scrubError(err, options.URL)
	}
	return client, nil
}

func dialContext(ctx context.Context, options SRTClientOptions) (*SRTClient, error) {
	config, addr, mode, err := parseURL(options)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	switch mode {
	case ModeCaller:
		conn, err := dialCaller(ctx, addr, config)
		if err != nil {
			return nil, err
		}
		client, err := dialWithConn(ctx, options, conn)
		if err != nil {
			conn.Close()
			return nil, err
		}
		return client, nil
	case ModeListener:
		return listen(ctx, options, config, addr)
	}
	return nil, fmt.Errorf("srt: mode %q is not supported, use caller or listener", mode)
}

// dialCaller runs the gosrt handshake, which takes no context, and
// abandons it when ctx ends.
func dialCaller(ctx context.Context, addr string, config gosrt.Config) (gosrt.Conn, error) {
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 && d < config.ConnectionTimeout {
			config.ConnectionTimeout = d
		}
	}
	type result struct {
		conn gosrt.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := gosrt.Dial("srt", addr, config)
		done <- result{conn, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, fmt.Errorf("srt: dial %s: %w", addr, r.err)
		}
		return r.conn, nil
	case <-ctx.Done():
		go func() {
			if r := <-done; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, fmt.Errorf("srt: dial %s: %w", addr, ctx.Err())
	}
}

// DialWithConn reads the transport stream from a connection set up
// elsewhere, for example accepted from a gosrt listener or server that
// serves many publishers. On error the caller closes conn; on success
// Close closes it.
func DialWithConn(options SRTClientOptions, conn gosrt.Conn) (*SRTClient, error) {
	return dialWithConn(context.Background(), options, conn)
}

func dialWithConn(ctx context.Context, options SRTClientOptions, conn gosrt.Conn) (*SRTClient, error) {
	if options.ReadWriteTimeout <= 0 {
		options.ReadWriteTimeout = 10 * time.Second
	}
	client := &SRTClient{
		Signals:             make(chan int, 100),
		OutgoingPacketQueue: make(chan *av.Packet, 3000),
		StreamID:            conn.StreamId(),
		options:             options,
		conn:                conn,
		demuxer:             ts.NewDemuxer(nil),
		readyCh:             make(chan struct{}),
		done:                make(chan struct{}),
	}
	client.demuxer.AnnexB = true
	client.watchdog = time.AfterFunc(options.ReadWriteTimeout, client.timeout)
	client.wg.Add(1)
	go client.readLoop()

	probe := time.NewTimer(options.ReadWriteTimeout)
	defer probe.Stop()
	select {
	case <-client.readyCh:
	case <-ctx.Done():
		client.shutdown()
		client.wg.Wait()
		return nil, fmt.Errorf("srt: probe: %w", ctx.Err())
	case <-client.done:
		// The peer left or the stream stalled before the codec data was
		// complete: keep what is known.
		client.mu.Lock()
		if !client.ready {
			client.finishProbe()
		}
		client.mu.Unlock()
	case <-probe.C:
		client.mu.Lock()
		if !client.ready {
			client.finishProbe()
		}
		client.mu.Unlock()
	}

	client.mu.Lock()
	// The codecs at the end of the probe: the first queued packets are
	// theirs even if the stream changed since.
	codecs, err, timedOut := client.probeCodecs, client.readErr, client.timedOut
	client.mu.Unlock()
	if len(codecs) == 0 {
		client.shutdown()
		client.wg.Wait()
		if err == nil || timedOut {
			err = ErrNoStreams
		}
		return nil, fmt.Errorf("srt: probe: %w", err)
	}
	client.CodecData = append([]av.CodecData(nil), codecs...)
	client.println("SRT stream", client.StreamID, "codecs", codecTypes(codecs))
	return client, nil
}

// secretKeys are the URL query keys whose values RedactURL hides.
var secretKeys = []string{"passphrase", "password", "pass", "token", "secret", "key"}

var secretRe = regexp.MustCompile(`(?i)([?&](?:` + strings.Join(secretKeys, "|") + `)=)[^&#]*`)
var userinfoRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*://[^/@:?#]*:)[^/@?#]*@`)

// RedactURL hides the passphrase and other secret query values (and a
// userinfo password) of an srt:// URL, for logs and errors. It works on
// strings that do not parse as URLs too.
func RedactURL(raw string) string {
	raw = userinfoRe.ReplaceAllString(raw, "${1}xxxxx@")
	return secretRe.ReplaceAllString(raw, "${1}xxxxx")
}

// scrubError replaces the URL and every secret value of it in the text of
// err, which may come from net/url or gosrt.
func scrubError(err error, raw string) error {
	msg := err.Error()
	clean := msg
	if raw != "" {
		clean = strings.ReplaceAll(clean, raw, RedactURL(raw))
	}
	if u, perr := url.Parse(raw); perr == nil {
		q := u.Query()
		for _, key := range secretKeys {
			for k, vs := range q {
				if !strings.EqualFold(k, key) {
					continue
				}
				for _, v := range vs {
					if v != "" {
						clean = strings.ReplaceAll(clean, v, "xxxxx")
					}
				}
			}
		}
		if p, ok := u.User.Password(); ok && p != "" {
			clean = strings.ReplaceAll(clean, p, "xxxxx")
		}
	} else {
		// Unparsable: hide whatever follows a secret key.
		for _, m := range secretRe.FindAllString(raw, -1) {
			if i := strings.IndexByte(m, '='); i >= 0 && i+1 < len(m) {
				clean = strings.ReplaceAll(clean, m[i+1:], "xxxxx")
			}
		}
	}
	if clean == msg {
		return err
	}
	return &redactedError{msg: clean, err: err}
}

// redactedError keeps errors.Is/As working on an error whose text was
// cleaned.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func parseURL(options SRTClientOptions) (config gosrt.Config, addr, mode string, err error) {
	u, err := url.Parse(options.URL)
	if err != nil {
		// url.Error repeats the URL; keep only the reason.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		err = fmt.Errorf("srt: invalid URL %s: %w", RedactURL(options.URL), err)
		return
	}
	if u.Scheme != "srt" {
		err = fmt.Errorf("srt: %s is not an srt:// URL", RedactURL(options.URL))
		return
	}
	config = gosrt.DefaultConfig()
	if options.DialTimeout > 0 {
		config.ConnectionTimeout = options.DialTimeout
	}
	if addr, err = config.UnmarshalURL(options.URL); err != nil {
		err = fmt.Errorf("srt: %s: %w", RedactURL(options.URL), err)
		return
	}
	mode = u.Query().Get("mode")
	if mode == "" || mode == "client" {
		mode = ModeCaller
	}
	if mode == "server" {
		mode = ModeListener
	}
	if mode == ModeCaller {
		if _, _, err = net.SplitHostPort(addr); err != nil {
			err = fmt.Errorf("srt: %s: %w", RedactURL(options.URL), err)
			return
		}
	}
	if err = config.Validate(); err != nil {
		err = fmt.Errorf("srt: %s: %w", RedactURL(options.URL), err)
	}
	return
}

// listen waits for the first caller that matches streamid and passphrase.
// Later callers are rejected while the client runs. Cancelling ctx or
// DialTimeout closes the listener.
func listen(ctx context.Context, options SRTClientOptions, config gosrt.Config, addr string) (*SRTClient, error) {
	streamID, passphrase := config.StreamId, config.Passphrase
	config.StreamId = ""
	ln, err := gosrt.Listen("srt", addr, config)
	if err != nil {
		return nil, fmt.Errorf("srt: listen %s: %w", addr, err)
	}
	waitCtx := ctx
	if options.DialTimeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, options.DialTimeout)
		defer cancel()
	}
	noCaller := func() error {
		if ctx.Err() != nil {
			return fmt.Errorf("srt: listen %s: %w", addr, ctx.Err())
		}
		return fmt.Errorf("srt: no caller on %s within %v", addr, options.DialTimeout)
	}
	stop := context.AfterFunc(waitCtx, ln.Close)
	var conn gosrt.Conn
	for conn == nil {
		req, err := ln.Accept2()
		if err != nil {
			if waitCtx.Err() != nil {
				err = noCaller()
			}
			ln.Close()
			return nil, err
		}
		conn = accept(req, streamID, passphrase)
	}
	if !stop() {
		// The context closed the listener, and with it conn.
		conn.Close()
		return nil, noCaller()
	}
	// The listener stays open while the client runs: closing a gosrt
	// listener closes its connections. Close it if ctx ends during the
	// probe.
	stop = context.AfterFunc(ctx, ln.Close)
	client, err := dialWithConn(ctx, options, conn)
	stop()
	if err != nil {
		conn.Close()
		ln.Close()
		return nil, err
	}
	// readLoop is already running and may shut down, which closes the
	// listener. Publish it under the same lock shutdown takes. If
	// shutdown already closed done, close the listener here: it never
	// saw this value.
	client.mu.Lock()
	select {
	case <-client.done:
		client.mu.Unlock()
		ln.Close()
		return client, nil
	default:
		client.listener = ln
		client.mu.Unlock()
	}
	go func() {
		for {
			req, err := ln.Accept2()
			if err != nil {
				return
			}
			req.Reject(gosrt.REJ_BACKLOG)
		}
	}()
	return client, nil
}

// accept answers a caller. A stream id other than the one asked for is
// rejected as not found (REJX_NOTFOUND, like an SRT server without that
// stream); a caller without encryption when a passphrase is set, or with
// encryption when none is, gets REJ_UNSECURE; a wrong passphrase gets
// REJ_BADSECRET.
func accept(req gosrt.ConnRequest, streamID, passphrase string) gosrt.Conn {
	if streamID != "" && req.StreamId() != streamID {
		req.Reject(gosrt.REJX_NOTFOUND)
		return nil
	}
	if req.IsEncrypted() != (passphrase != "") {
		req.Reject(gosrt.REJ_UNSECURE)
		return nil
	}
	if passphrase != "" {
		if err := req.SetPassphrase(passphrase); err != nil {
			req.Reject(gosrt.REJ_BADSECRET)
			return nil
		}
	}
	conn, err := req.Accept()
	if err != nil {
		return nil
	}
	return conn
}

// Streams returns the current codec data, video first.
func (client *SRTClient) Streams() ([]av.CodecData, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return append([]av.CodecData(nil), client.codecs...), nil
}

// ReadPacket returns the next packet from OutgoingPacketQueue. It returns
// ErrClosed (or the read error) once the stream ended and the queue is
// drained.
func (client *SRTClient) ReadPacket() (av.Packet, error) {
	select {
	case pkt := <-client.OutgoingPacketQueue:
		return *pkt, nil
	case <-client.done:
	}
	select {
	case pkt := <-client.OutgoingPacketQueue:
		return *pkt, nil
	default:
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.readErr != nil && client.readErr != io.EOF {
		return av.Packet{}, client.readErr
	}
	return av.Packet{}, ErrClosed
}

// Close ends the connection (and the listener in listener mode). Packets
// already queued stay readable.
func (client *SRTClient) Close() {
	client.shutdown()
	client.wg.Wait()
}

// RemoteAddr is the address of the SRT peer.
func (client *SRTClient) RemoteAddr() net.Addr {
	return client.conn.RemoteAddr()
}

func (client *SRTClient) shutdown() {
	client.closeOnce.Do(func() {
		close(client.done)
		client.watchdog.Stop()
		client.conn.Close()
		client.mu.Lock()
		ln := client.listener
		client.mu.Unlock()
		if ln != nil {
			ln.Close()
		}
	})
}

func (client *SRTClient) timeout() {
	client.mu.Lock()
	client.timedOut = true
	if client.readErr == nil {
		client.readErr = fmt.Errorf("srt: no data for %v", client.options.ReadWriteTimeout)
	}
	client.mu.Unlock()
	client.conn.Close()
}

func (client *SRTClient) println(v ...interface{}) {
	if client.options.Debug {
		log.Println(v...)
	}
}

func (client *SRTClient) signal(s int) {
	select {
	case client.Signals <- s:
	default:
	}
}

func (client *SRTClient) readLoop() {
	defer client.wg.Done()
	defer func() {
		client.shutdown()
		client.signal(SignalStreamRTPStop)
	}()
	buf := make([]byte, 64*1024)
	for {
		n, err := client.conn.Read(buf)
		if n > 0 {
			client.watchdog.Reset(client.options.ReadWriteTimeout)
			out, updateAt := client.handle(buf[:n])
			for i, pkt := range out {
				if i == updateAt {
					client.signal(SignalCodecUpdate)
				}
				select {
				case client.OutgoingPacketQueue <- pkt:
				case <-client.done:
					return
				}
			}
			if updateAt >= len(out) {
				client.signal(SignalCodecUpdate)
			}
		}
		if err != nil {
			select {
			case <-client.done:
				return // Close
			default:
			}
			client.mu.Lock()
			if client.readErr == nil {
				client.readErr = err
			}
			client.mu.Unlock()
			client.println("SRT read", err)
			return
		}
	}
}

// handle demuxes one read. It returns the packets to queue and, when the
// codec data changed, the index in out of the first packet after the
// change (len(out) when none follows), else -1. readLoop sends
// SignalCodecUpdate right before that packet.
func (client *SRTClient) handle(b []byte) (out []*av.Packet, updateAt int) {
	updateAt = -1
	update := false
	client.pending = append(client.pending, b...)
	data := client.pending
	// Resynchronize on the TS sync byte.
	for len(data) >= tsPacketSize && (data[0] != 0x47 || (len(data) >= 2*tsPacketSize && data[tsPacketSize] != 0x47)) {
		i := bytes.IndexByte(data[1:], 0x47)
		if i < 0 {
			data = data[len(data):]
			break
		}
		data = data[1+i:]
	}
	n := len(data) / tsPacketSize * tsPacketSize
	if err := client.demuxer.Feed(data[:n]); err != nil {
		client.println("SRT demux", err)
	}
	client.pending = append(client.pending[:0], data[n:]...)

	client.mu.Lock()
	defer client.mu.Unlock()
	types, tsCodecs, havePMT := client.demuxer.FedStreams()
	if havePMT && client.video == nil && client.audio == nil {
		client.pickTracks(types)
	}
	for {
		pkt, _, ok := client.demuxer.Pop()
		if !ok {
			break
		}
		var t *track
		switch {
		case client.video != nil && pkt.Idx == client.video.tsIdx:
			t = client.video
		case client.audio != nil && pkt.Idx == client.audio.tsIdx:
			t = client.audio
			if t.codec == nil && int(pkt.Idx) < len(tsCodecs) {
				t.codec = tsCodecs[pkt.Idx]
			}
		default:
			continue
		}
		p, changed := client.convert(t, pkt)
		if changed && client.ready {
			if !update {
				update, updateAt = true, len(out)
			}
		}
		if p == nil {
			continue
		}
		if !client.ready {
			client.waiting = append(client.waiting, p)
			continue
		}
		if client.included(t) {
			client.stamp(t, p)
			out = append(out, p)
		}
	}
	if !client.ready && havePMT && client.allReady() {
		out = client.finishProbe()
	}
	if update {
		client.rebuildCodecs()
	}
	return out, updateAt
}

// pickTracks takes the first H.264/H.265 and the first AAC stream.
func (client *SRTClient) pickTracks(types []uint8) {
	for i, typ := range types {
		switch typ {
		case tsio.ElementaryStreamTypeH264, tsio.ElementaryStreamTypeH265:
			if client.video == nil {
				client.video = &track{tsIdx: int8(i), typ: av.H264}
				if typ == tsio.ElementaryStreamTypeH265 {
					client.video.typ = av.H265
				}
			}
		case tsio.ElementaryStreamTypeAdtsAAC:
			if client.audio == nil && !client.options.DisableAudio {
				client.audio = &track{tsIdx: int8(i), typ: av.AAC}
			}
		}
	}
	if client.video == nil && client.audio == nil {
		client.println("SRT: no supported stream in the PMT, stream types", types)
	}
}

func (client *SRTClient) allReady() bool {
	if client.video == nil && client.audio == nil {
		return false
	}
	return (client.video == nil || client.video.codec != nil) && (client.audio == nil || client.audio.codec != nil)
}

func (client *SRTClient) included(t *track) bool {
	return t.idx >= 0 && t.codec != nil
}

// finishProbe fixes the stream indexes with the streams whose codec data
// is known and returns the packets held back since the first video key
// frame. Called with mu held.
func (client *SRTClient) finishProbe() (out []*av.Packet) {
	client.ready = true
	for _, t := range []*track{client.video, client.audio} {
		if t == nil {
			continue
		}
		t.idx = -1
		if t.codec != nil {
			t.idx = int8(len(client.codecs))
			client.codecs = append(client.codecs, t.codec)
		}
	}
	keyframe := client.video == nil || client.video.codec == nil
	for _, p := range client.waiting {
		t := client.audio
		if client.video != nil && p.Idx == client.video.tsIdx {
			t = client.video
			keyframe = keyframe || p.IsKeyFrame
		}
		if t == nil || !client.included(t) || !keyframe {
			continue
		}
		client.stamp(t, p)
		out = append(out, p)
	}
	client.waiting = nil
	client.probeCodecs = append([]av.CodecData(nil), client.codecs...)
	close(client.readyCh)
	return out
}

func (client *SRTClient) rebuildCodecs() {
	// A new slice: Streams and Dial hand out the old one.
	client.codecs = append([]av.CodecData(nil), client.codecs...)
	for _, t := range []*track{client.video, client.audio} {
		if t != nil && t.idx >= 0 && t.codec != nil {
			client.codecs[t.idx] = t.codec
		}
	}
}

// stamp sets Idx and makes Time continuous across the 33-bit wrap and
// relative to the first packet.
func (client *SRTClient) stamp(t *track, p *av.Packet) {
	raw := p.Time
	if t.seen && raw+ptsWrap/2 < t.last {
		t.offset += ptsWrap
	} else if t.seen && raw > t.last+ptsWrap/2 {
		t.offset -= ptsWrap
	}
	t.last, t.seen = raw, true
	abs := raw + t.offset
	if !client.baseSet {
		client.base, client.baseSet = abs, true
	}
	p.Time = abs - client.base
	if p.Time < 0 {
		p.Time = 0
	}
	p.Idx = t.idx
}

// convert turns a TS frame into a packet. Video comes from the demuxer in
// AnnexB form (a 4-byte length, then the PES payload); its parameter sets
// update the codec data. changed reports new codec data. Idx stays the TS
// stream index until stamp.
func (client *SRTClient) convert(t *track, pkt av.Packet) (p *av.Packet, changed bool) {
	if t.typ == av.AAC {
		if len(pkt.Data) == 0 {
			return nil, false
		}
		return &pkt, false
	}
	if len(pkt.Data) < 5 {
		return nil, false
	}
	var nalus [][]byte
	if t.typ == av.H265 {
		nalus, _ = h265parser.SplitNALUs(pkt.Data[4:])
	} else {
		nalus, _ = h264parser.SplitNALUs(pkt.Data[4:])
	}
	var vps, sps, pps []byte
	keyframe := false
	size := 0
	keep := nalus[:0]
	for _, nalu := range nalus {
		if len(nalu) < 2 {
			continue
		}
		if t.typ == av.H265 {
			switch typ := (nalu[0] >> 1) & 0x3f; {
			case typ == h265parser.NAL_UNIT_VPS:
				vps = nalu
				continue
			case typ == h265parser.NAL_UNIT_SPS:
				sps = nalu
				continue
			case typ == h265parser.NAL_UNIT_PPS:
				pps = nalu
				continue
			case typ == h265parser.NAL_UNIT_ACCESS_UNIT_DELIMITER:
				continue
			case typ >= h265parser.NAL_UNIT_CODED_SLICE_BLA_W_LP && typ <= h265parser.NAL_UNIT_CODED_SLICE_CRA:
				keyframe = true
			}
		} else {
			switch nalu[0] & 0x1f {
			case h264parser.NALU_SPS:
				sps = nalu
				continue
			case h264parser.NALU_PPS:
				pps = nalu
				continue
			case h264parser.NALU_AUD:
				continue
			case 5: // IDR slice
				keyframe = true
			}
		}
		keep = append(keep, nalu)
		size += 4 + len(nalu)
	}
	changed = client.updateParams(t, vps, sps, pps)
	if len(keep) == 0 || t.codec == nil {
		return nil, changed
	}
	data := make([]byte, 0, size)
	for _, nalu := range keep {
		n := len(nalu)
		data = append(data, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		data = append(data, nalu...)
	}
	pkt.Data = data
	pkt.IsKeyFrame = keyframe
	if pkt.Duration <= 0 {
		pkt.Duration = 40 * time.Millisecond
	}
	return &pkt, changed
}

// updateParams keeps the latest parameter sets and rebuilds the codec data
// when they change. Called with mu held.
func (client *SRTClient) updateParams(t *track, vps, sps, pps []byte) bool {
	if vps == nil && sps == nil && pps == nil {
		return false
	}
	nvps, nsps, npps := t.vps, t.sps, t.pps
	if vps != nil {
		nvps = vps
	}
	if sps != nil {
		nsps = sps
	}
	if pps != nil {
		npps = pps
	}
	if t.codec != nil && bytes.Equal(nvps, t.vps) && bytes.Equal(nsps, t.sps) && bytes.Equal(npps, t.pps) {
		return false
	}
	t.vps = append([]byte(nil), nvps...)
	t.sps = append([]byte(nil), nsps...)
	t.pps = append([]byte(nil), npps...)
	var codec av.CodecData
	var err error
	if t.typ == av.H265 {
		if len(t.vps) == 0 || len(t.sps) == 0 || len(t.pps) == 0 {
			return false
		}
		codec, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(t.vps, t.sps, t.pps)
	} else {
		if len(t.sps) == 0 || len(t.pps) == 0 {
			return false
		}
		codec, err = h264parser.NewCodecDataFromSPSAndPPS(t.sps, t.pps)
	}
	if err != nil {
		client.println("SRT: bad parameter sets", err)
		return false
	}
	changed := t.codec != nil
	t.codec = codec
	if changed {
		client.println("SRT: codec data changed")
	}
	return changed
}

func codecTypes(codecs []av.CodecData) (s []string) {
	for _, c := range codecs {
		s = append(s, c.Type().String())
	}
	return
}
