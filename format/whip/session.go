package whip

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/rtcp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/samplebuilder"
)

// Session is one published stream. It is an av.Demuxer: call Streams,
// then ReadPacket from one goroutine until it returns an error. Close,
// Done and the getters are safe for concurrent use.
type Session struct {
	srv        *Server
	id         string
	path       string
	remoteAddr string
	userAgent  string
	created    time.Time

	pc *webrtc.PeerConnection

	mu      sync.Mutex
	inputs  []*input // one per accepted m-line kind, video first
	t0      time.Time
	err     error
	ready   chan struct{} // every input has codec data
	isReady bool

	pkts      chan packet
	connected chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	connOnce  sync.Once

	streamsOnce sync.Once
	streams     []av.CodecData
	streamsErr  error
	index       map[*input]int8
	pending     *packet // ReadPacket only: the key frame after ErrCodecChanged

	videoSSRC atomic.Uint32
}

type input struct {
	kind  webrtc.RTPCodecType
	codec av.CodecData // nil until known
}

type packet struct {
	in    *input
	pkt   av.Packet
	codec av.CodecData // set: the codec of in changes before pkt
}

func newSession(srv *Server, id string, r *http.Request) *Session {
	return &Session{
		srv:        srv,
		id:         id,
		path:       r.URL.Path,
		remoteAddr: r.RemoteAddr,
		userAgent:  r.UserAgent(),
		created:    time.Now(),
		ready:      make(chan struct{}),
		pkts:       make(chan packet, 1024),
		connected:  make(chan struct{}),
		done:       make(chan struct{}),
	}
}

// ID is the session ID, the last element of the Location URL.
func (s *Session) ID() string { return s.id }

// Path is the URL path the offer was POSTed to, e.g. "/whip/live". Use it
// as the stream name.
func (s *Session) Path() string { return s.path }

// RemoteAddr is the HTTP client address of the publisher.
func (s *Session) RemoteAddr() string { return s.remoteAddr }

// UserAgent is the HTTP User-Agent of the publisher.
func (s *Session) UserAgent() string { return s.userAgent }

// Created is when the offer arrived.
func (s *Session) Created() time.Time { return s.created }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err is why the session ended: io.EOF after DELETE or Close, nil while
// it runs.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends the session. ReadPacket then returns io.EOF.
func (s *Session) Close() error {
	s.closeWith(io.EOF)
	return nil
}

func (s *Session) closeWith(err error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.err = err
		pc := s.pc
		s.mu.Unlock()
		close(s.done)
		s.srv.remove(s)
		if pc != nil {
			go pc.Close() // never from inside a pion callback
		}
	})
}

// answer sets up the peer connection and returns the SDP answer with
// every candidate gathered within GatherTimeout.
func (s *Session) answer(ctx context.Context, offer string) (string, error) {
	pc, err := s.srv.newPeerConnection()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.pc = pc
	s.mu.Unlock()
	select {
	case <-s.done: // closed meanwhile
		pc.Close()
		return "", s.Err()
	default:
	}

	pc.OnConnectionStateChange(func(webrtc.PeerConnectionState) {
		switch pc.ConnectionState() {
		case webrtc.PeerConnectionStateConnected:
			s.connOnce.Do(func() { close(s.connected) })
		case webrtc.PeerConnectionStateFailed:
			s.closeWith(ErrFailed)
		case webrtc.PeerConnectionStateClosed:
			s.closeWith(io.EOF)
		}
	})
	pc.OnTrack(s.onTrack)

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return "", fmt.Errorf("whip: bad offer: %w", err)
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("whip: create answer: %w", err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		return "", fmt.Errorf("whip: set answer: %w", err)
	}

	inputs, err := acceptedKinds(ans.SDP)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.inputs = inputs
	s.mu.Unlock()

	wait := s.srv.opts.GatherTimeout
	if wait <= 0 {
		wait = DefaultGatherTimeout
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-gathered:
	case <-timer.C:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.done:
		return "", s.Err()
	}
	s.startConnectTimer()
	return pc.LocalDescription().SDP, nil
}

// acceptedKinds lists the media kinds of the answer that will carry
// media: one input per kind, video first.
func acceptedKinds(answer string) ([]*input, error) {
	var d sdp.SessionDescription
	if err := d.UnmarshalString(answer); err != nil {
		return nil, fmt.Errorf("%w: parse answer: %v", errInternal, err)
	}
	var video, audio bool
	for _, m := range d.MediaDescriptions {
		if m.MediaName.Port.Value == 0 {
			continue
		}
		if _, ok := m.Attribute("inactive"); ok {
			continue
		}
		switch m.MediaName.Media {
		case "video":
			video = true
		case "audio":
			audio = true
		}
	}
	var out []*input
	if video {
		out = append(out, &input{kind: webrtc.RTPCodecTypeVideo})
	}
	if audio {
		out = append(out, &input{kind: webrtc.RTPCodecTypeAudio})
	}
	if len(out) == 0 {
		return nil, ErrNoTracks
	}
	return out, nil
}

func (s *Session) startConnectTimer() {
	wait := s.srv.opts.ConnectTimeout
	if wait <= 0 {
		wait = DefaultConnectTimeout
	}
	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
			s.closeWith(ErrConnectTimeout)
		case <-s.connected:
		case <-s.done:
		}
	}()
}

// Streams waits until every track has sent enough to describe it (video
// needs SPS and PPS, usually with the first key frame) and returns the
// codecs, video first. Tracks still unknown after ProbeTimeout are left
// out.
func (s *Session) Streams() ([]av.CodecData, error) {
	s.probe()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streamsErr != nil {
		return nil, s.streamsErr
	}
	return append([]av.CodecData(nil), s.streams...), nil
}

// probe waits once for the codecs and fixes the stream indexes.
func (s *Session) probe() {
	s.streamsOnce.Do(func() {
		wait := s.srv.opts.ProbeTimeout
		if wait <= 0 {
			wait = DefaultProbeTimeout
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-s.ready:
		case <-timer.C:
		case <-s.done:
			s.streamsErr = s.Err()
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.index = map[*input]int8{}
		for _, in := range s.inputs {
			if in.codec != nil {
				s.index[in] = int8(len(s.streams))
				s.streams = append(s.streams, in.codec)
			}
		}
		if len(s.streams) == 0 {
			s.streamsErr = ErrProbeTimeout
		}
	})
}

// ReadPacket returns the next packet. Packet.Idx indexes the slice
// Streams returned; Time starts near zero and is shared by all tracks.
// ErrCodecChanged is not the end of the session: call Streams and read on.
func (s *Session) ReadPacket() (av.Packet, error) {
	s.probe()
	if s.streamsErr != nil {
		return av.Packet{}, s.streamsErr
	}
	if p := s.pending; p != nil {
		s.pending = nil
		return p.pkt, nil
	}
	for {
		select {
		case p := <-s.pkts:
			idx, ok := s.index[p.in]
			if !ok {
				continue
			}
			p.pkt.Idx = idx
			if p.codec != nil {
				s.mu.Lock()
				s.streams[idx] = p.codec
				s.mu.Unlock()
				s.pending = &p
				return av.Packet{}, ErrCodecChanged
			}
			return p.pkt, nil
		case <-s.done:
			return av.Packet{}, s.Err()
		}
	}
}

// setCodec records the codec of a track and reports readiness.
func (s *Session) setCodec(in *input, c av.CodecData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.codec != nil {
		return
	}
	in.codec = c
	for _, v := range s.inputs {
		if v.codec == nil {
			return
		}
	}
	if !s.isReady {
		s.isReady = true
		close(s.ready)
	}
}

// base is the session time of a track's first packet.
func (s *Session) base(now time.Time) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t0.IsZero() {
		s.t0 = now
	}
	return now.Sub(s.t0)
}

// RequestKeyFrame asks the publisher for a key frame (RTCP PLI). It is
// safe to call from any goroutine.
func (s *Session) RequestKeyFrame() error {
	ssrc := s.videoSSRC.Load()
	if ssrc == 0 {
		return nil // no video yet
	}
	return s.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
}

func (s *Session) emit(in *input, pkt av.Packet) bool {
	return s.send(packet{in: in, pkt: pkt})
}

func (s *Session) send(p packet) bool {
	select {
	case s.pkts <- p:
		return true
	case <-s.done:
		return false
	}
}

func (s *Session) inputFor(kind webrtc.RTPCodecType) *input {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, in := range s.inputs {
		if in.kind == kind && in.codec == nil {
			return in
		}
	}
	return nil
}

func (s *Session) onTrack(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
	in := s.inputFor(t.Kind())
	if in == nil { // a second track of the same kind
		go drain(t)
		return
	}
	c := t.Codec()
	mime := strings.ToLower(c.MimeType)
	switch {
	case mime == strings.ToLower(webrtc.MimeTypeH264):
		s.readH264(in, t)
	case mime == strings.ToLower(webrtc.MimeTypeOpus):
		layout := av.CH_MONO
		if strings.Contains(c.SDPFmtpLine, "stereo=1") || c.Channels == 2 {
			layout = av.CH_STEREO
		}
		s.readAudio(in, t, codec.NewOpusCodecData(48000, layout))
	case mime == strings.ToLower(webrtc.MimeTypePCMA):
		s.readAudio(in, t, codec.NewPCMAlawCodecData())
	case mime == strings.ToLower(webrtc.MimeTypePCMU):
		s.readAudio(in, t, codec.NewPCMMulawCodecData())
	default:
		drain(t)
	}
}

func drain(t *webrtc.TrackRemote) {
	for {
		if _, _, err := t.ReadRTP(); err != nil {
			return
		}
	}
}

// clock turns 32-bit RTP timestamps into session time.
type clock struct {
	rate    int64
	started bool
	base    time.Duration
	first   uint32
	last    uint32
	ext     int64 // last, unwrapped, relative to first
}

func (c *clock) time(s *Session, ts uint32) time.Duration {
	if !c.started {
		c.started = true
		c.base = s.base(time.Now())
		c.first, c.last = ts, ts
	}
	c.ext += int64(int32(ts - c.last))
	c.last = ts
	return c.base + time.Duration(c.ext*int64(time.Second)/c.rate)
}

func (s *Session) readAudio(in *input, t *webrtc.TrackRemote, cd av.AudioCodecData) {
	s.setCodec(in, cd)
	clk := clock{rate: int64(t.Codec().ClockRate)}
	if clk.rate == 0 {
		clk.rate = int64(cd.SampleRate())
	}
	var lastSeq uint16
	started := false
	for {
		p, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		if len(p.Payload) == 0 {
			continue
		}
		if started && int16(p.SequenceNumber-lastSeq) <= 0 { // late or repeated
			continue
		}
		started, lastSeq = true, p.SequenceNumber
		pkt := av.Packet{Time: clk.time(s, p.Timestamp), Data: append([]byte(nil), p.Payload...)}
		if d, err := cd.PacketDuration(pkt.Data); err == nil {
			pkt.Duration = d
		}
		if !s.emit(in, pkt) {
			return
		}
	}
}

func (s *Session) readH264(in *input, t *webrtc.TrackRemote) {
	var sps, pps []byte
	if fmtpSPS, fmtpPPS := spropParameterSets(t.Codec().SDPFmtpLine); fmtpSPS != nil {
		sps, pps = fmtpSPS, fmtpPPS
	}
	var cd *h264parser.CodecData

	sb := samplebuilder.New(512, &codecs.H264Packet{IsAVC: true}, 90000, samplebuilder.WithMaxTimeDelay(500*time.Millisecond))
	clk := clock{rate: 90000}
	needKey := true
	s.videoSSRC.Store(uint32(t.SSRC()))
	every := s.srv.opts.KeyFrameInterval
	if every == 0 {
		every = DefaultKeyFrameInterval
	}
	var lastPLI, lastKey time.Time
	pli := func() {
		if time.Since(lastPLI) < 500*time.Millisecond {
			return
		}
		lastPLI = time.Now()
		s.RequestKeyFrame()
	}
	pli()

	for {
		p, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		sb.Push(p)
		if every > 0 && !lastKey.IsZero() && time.Since(lastKey) > every && time.Since(lastPLI) > every {
			pli()
		}
		for sample := sb.Pop(); sample != nil; sample = sb.Pop() {
			if sample.PrevDroppedPackets > 0 {
				needKey = true
				pli()
			}
			nalus := splitAVCC(sample.Data)
			key := false
			var auSPS, auPPS []byte
			for _, n := range nalus {
				switch n[0] & 0x1f {
				case h264parser.NALU_SPS:
					sps, auSPS = n, n
				case h264parser.NALU_PPS:
					pps, auPPS = n, n
				case 5:
					key = true
				}
			}
			var changed av.CodecData
			if cd == nil && sps != nil && pps != nil {
				c, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
				if err == nil {
					cd = &c
					s.setCodec(in, c)
				}
			} else if cd != nil && key && auSPS != nil && auPPS != nil &&
				(!bytes.Equal(auSPS, cd.SPS()) || !bytes.Equal(auPPS, cd.PPS())) {
				// New parameter sets, e.g. a browser raised the resolution.
				if c, err := h264parser.NewCodecDataFromSPSAndPPS(auSPS, auPPS); err == nil {
					cd = &c
					changed = c
				}
			}
			tm := clk.time(s, sample.PacketTimestamp)
			if needKey && !(key && cd != nil) {
				pli()
				continue
			}
			needKey = false
			if key {
				lastKey = time.Now()
			}
			data := frame(nalus, cd)
			if len(data) == 0 {
				continue
			}
			if !s.send(packet{in: in, pkt: av.Packet{IsKeyFrame: key, Time: tm, Data: data}, codec: changed}) {
				return
			}
		}
	}
}

// frame joins the NAL units of an access unit in AVCC form, without AUD
// and without SPS and PPS equal to the codec data (changed ones stay
// in-band for the decoder).
func frame(nalus [][]byte, cd *h264parser.CodecData) []byte {
	var out []byte
	for _, n := range nalus {
		switch n[0] & 0x1f {
		case h264parser.NALU_SPS:
			if string(n) == string(cd.SPS()) {
				continue
			}
		case h264parser.NALU_PPS:
			if string(n) == string(cd.PPS()) {
				continue
			}
		case 9: // access unit delimiter
			continue
		}
		out = append(out, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
		out = append(out, n...)
	}
	return out
}

func splitAVCC(b []byte) [][]byte {
	var out [][]byte
	for len(b) >= 4 {
		n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
		b = b[4:]
		if n <= 0 || n > len(b) {
			break
		}
		out = append(out, b[:n])
		b = b[n:]
	}
	return out
}

// spropParameterSets reads SPS and PPS from an H264 fmtp line.
func spropParameterSets(fmtp string) (sps, pps []byte) {
	for _, kv := range strings.Split(fmtp, ";") {
		v, ok := strings.CutPrefix(strings.TrimSpace(kv), "sprop-parameter-sets=")
		if !ok {
			continue
		}
		for _, p := range strings.Split(v, ",") {
			b, err := base64.StdEncoding.DecodeString(p)
			if err != nil || len(b) == 0 {
				continue
			}
			switch b[0] & 0x1f {
			case h264parser.NALU_SPS:
				sps = b
			case h264parser.NALU_PPS:
				pps = b
			}
		}
	}
	return
}

var _ av.Demuxer = (*Session)(nil)
