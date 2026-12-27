// Package webrtcv4 sends av.Packet streams to a WebRTC peer (usually a
// browser) with pion/webrtc v4.
//
// It is built for a fast first frame and correct timing:
//
//   - Answer returns as soon as the candidates gathered within
//     Options.GatherTimeout are known, instead of waiting for every STUN
//     server on every interface.
//   - Nothing is sent before the peer is connected (ICE and DTLS); video
//     then starts at the first key frame. Callers that keep a GOP cache
//     should start feeding a viewer after Connected fires, beginning at
//     the cached key frame, so the picture appears at once.
//   - RTP timestamps come from av.Packet.Time, so frame timing and
//     audio/video sync follow the source.
//   - All methods are safe for concurrent use except WritePacket and
//     UpdateCodec, which belong to one goroutine.
//
// Each video packet must hold one whole access unit (all slices of a
// picture), as format/rtsp produces. SPS and PPS are put in front of key
// frames that lack them.
package webrtcv4

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// Errors returned by the muxer.
var (
	ErrNoTracks       = errors.New("webrtcv4: no codec the peer can play (need H264, H265 if the browser supports it, 8 kHz PCMA/PCMU or Opus)")
	ErrHeaderWritten  = errors.New("webrtcv4: header already written")
	ErrNoHeader       = errors.New("webrtcv4: header not written")
	ErrClosed         = errors.New("webrtcv4: peer connection closed")
	ErrFailed         = errors.New("webrtcv4: peer connection failed")
	ErrConnectTimeout = errors.New("webrtcv4: peer did not connect in time")
	ErrCodecChanged   = errors.New("webrtcv4: codec type changed")
)

// Defaults for zero Options fields.
const (
	DefaultGatherTimeout  = time.Second
	DefaultSTUNTimeout    = time.Second
	DefaultConnectTimeout = 30 * time.Second
)

// Options configure a Muxer. The zero value works on a LAN.
type Options struct {
	// ICEServers are STUN/TURN URLs. There is no default server.
	ICEServers    []string
	ICEUsername   string
	ICECredential string

	// ICECandidates are public IPs of a 1:1 NAT, announced instead of the
	// local host addresses.
	ICECandidates []string

	// PortMin and PortMax limit the local UDP ports.
	PortMin, PortMax uint16

	// GatherTimeout bounds the wait for local ICE candidates before Answer
	// returns. The answer carries every candidate gathered by then; host
	// candidates are ready almost at once. Default 1s. Negative means do not
	// wait at all (use with OnICECandidate for trickle ICE).
	GatherTimeout time.Duration

	// STUNTimeout bounds each STUN request while gathering. Default 1s
	// (pion uses 5s).
	STUNTimeout time.Duration

	// ConnectTimeout closes the peer if it does not connect in time.
	// Default 30s. Negative disables it.
	ConnectTimeout time.Duration

	// NetworkTypes limits the candidate networks, e.g. UDP4 only. Empty
	// keeps the pion default.
	NetworkTypes []webrtc.NetworkType

	// InterfaceFilter, when set, keeps only the interfaces it returns true
	// for. Skipping VPN or container bridges speeds up gathering.
	InterfaceFilter func(name string) bool

	// OnICECandidate, when set, receives local candidates as they are
	// gathered (trickle ICE); nil means gathering is complete. It may be
	// called before Answer returns: queue candidates until the answer has
	// reached the peer.
	OnICECandidate func(*webrtc.ICECandidateInit)

	// OnKeyFrameRequest, when set, is called when the peer asks for a key
	// frame (RTCP PLI or FIR), e.g. after packet loss. It must not block.
	OnKeyFrameRequest func()

	// Configure, when set, is called last and may change any pion setting,
	// e.g. SetICEUDPMux to serve every peer on one UDP port.
	Configure func(*webrtc.SettingEngine)
}

// Muxer is one WebRTC peer. Call Answer (or WriteHeader) once, then
// WritePacket from one goroutine until it returns an error or Done fires.
type Muxer struct {
	opts          Options
	streamID      string
	configurePeer func(*webrtc.PeerConnection)

	headerOnce atomic.Bool
	mu         sync.Mutex
	pc         *webrtc.PeerConnection
	err        error

	// Set by Answer before it returns; read-only afterwards.
	tracks   map[int8]*track
	hasVideo bool

	connected     chan struct{}
	connectedOnce sync.Once
	live          atomic.Bool

	done      chan struct{}
	closeOnce sync.Once

	videoStarted bool // WritePacket only
}

// NewMuxer creates a muxer. No network resources are used until Answer.
func NewMuxer(opts Options) *Muxer {
	return NewMuxerWithStream(opts, "vdk", nil)
}

// NewMuxerWithStream sets the SDP stream ID and optionally installs peer
// handlers before the remote offer is applied. The muxer owns the peer and
// its connection state and ICE candidate handlers.
func NewMuxerWithStream(opts Options, id string, configure func(*webrtc.PeerConnection)) *Muxer {
	return &Muxer{streamID: id, configurePeer: configure,
		opts:      opts,
		tracks:    map[int8]*track{},
		connected: make(chan struct{}),
		done:      make(chan struct{}),
	}
}

// Supported reports whether a codec can be sent without transcoding:
// H264, H265, Opus, and 8 kHz mono PCMA/PCMU. H265 plays only in browsers
// that offer it (Chrome, Edge and Safari with hardware decoding; not
// Firefox); Answer skips it for the others.
func Supported(c av.CodecData) bool {
	if c == nil {
		return false
	}
	switch c.Type() {
	case av.H264, av.H265, av.OPUS:
		return true
	case av.PCM_ALAW, av.PCM_MULAW:
		a, ok := c.(av.AudioCodecData)
		return ok && a.SampleRate() == 8000 && a.ChannelLayout().Count() == 1
	}
	return false
}

// WriteHeader is Answer with base64 SDP in and out, as in webrtcv3.
func (m *Muxer) WriteHeader(codecs []av.CodecData, offer64 string) (string, error) {
	offer, err := base64.StdEncoding.DecodeString(offer64)
	if err != nil {
		err = fmt.Errorf("webrtcv4: offer is not base64: %w", err)
		m.closeWith(err)
		return "", err
	}
	answer, err := m.Answer(context.Background(), codecs, string(offer))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString([]byte(answer)), nil
}

// Answer creates the peer connection for the offer and returns the SDP
// answer. Codecs that WebRTC cannot carry, or that the offer has no
// m-line for, are skipped; their packets are ignored. On error the muxer
// is closed.
func (m *Muxer) Answer(ctx context.Context, codecs []av.CodecData, offer string) (answer string, err error) {
	if !m.headerOnce.CompareAndSwap(false, true) {
		return "", ErrHeaderWritten
	}
	defer func() {
		if err != nil {
			m.closeWith(err)
			m.closePeer()
		}
	}()
	if err := m.Err(); err != nil {
		return "", err
	}

	pc, err := m.newPeerConnection()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.pc = pc
	closed := m.err != nil
	m.mu.Unlock()
	if closed { // Close ran while pc was being created
		return "", m.Err()
	}

	if m.configurePeer != nil {
		m.configurePeer(pc)
	}
	pc.OnConnectionStateChange(func(webrtc.PeerConnectionState) {
		// Handlers run in their own goroutines and may arrive out of
		// order, so look at the current state, not the argument.
		m.onState(pc.ConnectionState())
	})
	if cb := m.opts.OnICECandidate; cb != nil {
		pc.OnICECandidate(func(c *webrtc.ICECandidate) {
			if c == nil {
				cb(nil)
				return
			}
			init := c.ToJSON()
			cb(&init)
		})
	}

	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return "", fmt.Errorf("webrtcv4: set offer: %w", err)
	}
	// Tracks are added after the offer so they take its transceivers.
	senders := map[int8]*webrtc.RTPSender{}
	for i, c := range codecs {
		if !Supported(c) {
			continue
		}
		// pion would fail to bind a codec the peer cannot decode.
		if c.Type() == av.H265 && !offers(offer, "H265") {
			continue
		}
		t, err := newTrackWithID(c, m.streamID)
		if err != nil {
			return "", err
		}
		sender, err := pc.AddTrack(t.local)
		if err != nil {
			return "", fmt.Errorf("webrtcv4: add %v track: %w", c.Type(), err)
		}
		m.tracks[int8(i)] = t
		senders[int8(i)] = sender
	}

	gathered := webrtc.GatheringCompletePromise(pc)
	sdp, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("webrtcv4: create answer: %w", err)
	}
	if err = pc.SetLocalDescription(sdp); err != nil {
		return "", fmt.Errorf("webrtcv4: set answer: %w", err)
	}

	// Keep only the tracks that made it into the answer.
	for idx, sender := range senders {
		if !negotiated(pc, sender) {
			delete(m.tracks, idx)
			continue
		}
		go m.readRTCP(sender)
		m.hasVideo = m.hasVideo || m.tracks[idx].video
	}
	if len(m.tracks) == 0 {
		return "", ErrNoTracks
	}

	m.waitGathering(ctx, gathered)
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = m.Err(); err != nil {
		return "", err
	}
	m.startConnectTimer()
	// LocalDescription includes every candidate gathered so far.
	return pc.LocalDescription().SDP, nil
}

// offers reports whether an SDP offer has an rtpmap for the codec.
func offers(sdp, codec string) bool {
	for _, line := range strings.Split(sdp, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "a=rtpmap:") {
			continue
		}
		if f := strings.Fields(line); len(f) == 2 && strings.HasPrefix(strings.ToUpper(f[1]), strings.ToUpper(codec)+"/") {
			return true
		}
	}
	return false
}

// negotiated reports whether the sender's transceiver is in the answer
// and sends media.
func negotiated(pc *webrtc.PeerConnection, s *webrtc.RTPSender) bool {
	for _, t := range pc.GetTransceivers() {
		if t.Sender() != s {
			continue
		}
		d := t.Direction()
		return t.Mid() != "" && (d == webrtc.RTPTransceiverDirectionSendonly || d == webrtc.RTPTransceiverDirectionSendrecv)
	}
	return false
}

func (m *Muxer) newPeerConnection() (*webrtc.PeerConnection, error) {
	o := m.opts
	var cfg webrtc.Configuration
	if len(o.ICEServers) > 0 {
		cfg.ICEServers = []webrtc.ICEServer{{
			URLs:       o.ICEServers,
			Username:   o.ICEUsername,
			Credential: o.ICECredential,
		}}
	}

	se := webrtc.SettingEngine{}
	stun := o.STUNTimeout
	if stun <= 0 {
		stun = DefaultSTUNTimeout
	}
	se.SetSTUNGatherTimeout(stun)
	if o.PortMin > 0 && o.PortMax > o.PortMin {
		if err := se.SetEphemeralUDPPortRange(o.PortMin, o.PortMax); err != nil {
			return nil, fmt.Errorf("webrtcv4: port range: %w", err)
		}
	}
	if len(o.ICECandidates) > 0 {
		err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External:        o.ICECandidates,
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteReplace,
		})
		if err != nil {
			return nil, fmt.Errorf("webrtcv4: ICE candidates: %w", err)
		}
	}
	if len(o.NetworkTypes) > 0 {
		se.SetNetworkTypes(o.NetworkTypes)
	}
	if o.InterfaceFilter != nil {
		se.SetInterfaceFilter(o.InterfaceFilter)
	}
	if o.Configure != nil {
		o.Configure(&se)
	}

	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	return api.NewPeerConnection(cfg)
}

func (m *Muxer) waitGathering(ctx context.Context, gathered <-chan struct{}) {
	wait := m.opts.GatherTimeout
	if wait < 0 {
		return
	}
	if wait == 0 {
		wait = DefaultGatherTimeout
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-gathered:
	case <-timer.C:
	case <-ctx.Done():
	case <-m.done:
	}
}

func (m *Muxer) startConnectTimer() {
	wait := m.opts.ConnectTimeout
	if wait < 0 {
		return
	}
	if wait == 0 {
		wait = DefaultConnectTimeout
	}
	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
			m.closeWith(ErrConnectTimeout)
			m.closePeer()
		case <-m.connected:
		case <-m.done:
		}
	}()
}

func (m *Muxer) onState(s webrtc.PeerConnectionState) {
	switch s {
	case webrtc.PeerConnectionStateConnected:
		// Media flows only once ICE and DTLS are both up.
		m.live.Store(true)
		m.connectedOnce.Do(func() { close(m.connected) })
	case webrtc.PeerConnectionStateFailed:
		m.closeWith(ErrFailed)
		go m.closePeer() // not from inside a pion callback
	case webrtc.PeerConnectionStateClosed:
		m.closeWith(ErrClosed)
	default:
		// Disconnected may recover; Failed follows if it does not.
		m.live.Store(false)
	}
}

func (m *Muxer) readRTCP(s *webrtc.RTPSender) {
	for {
		pkts, _, err := s.ReadRTCP()
		if err != nil {
			return
		}
		if m.opts.OnKeyFrameRequest == nil {
			continue
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				m.opts.OnKeyFrameRequest()
			}
		}
	}
}

// AddICECandidate adds a remote candidate received by trickle ICE.
func (m *Muxer) AddICECandidate(c webrtc.ICECandidateInit) error {
	m.mu.Lock()
	pc := m.pc
	m.mu.Unlock()
	if pc == nil {
		return ErrNoHeader
	}
	return pc.AddICECandidate(c)
}

// Connected is closed once media can flow to the peer.
func (m *Muxer) Connected() <-chan struct{} { return m.connected }

// Done is closed when the peer is gone or Close was called.
func (m *Muxer) Done() <-chan struct{} { return m.done }

// Err returns why the muxer is done, or nil while it is running.
func (m *Muxer) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

// Close closes the peer connection and waits for its sockets to be
// released. It is safe to call more than once.
func (m *Muxer) Close() error {
	m.closeWith(ErrClosed)
	return m.closePeer()
}

// closeWith records why the muxer ended and fires Done, once.
func (m *Muxer) closeWith(reason error) {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.err = reason
		m.mu.Unlock()
		m.live.Store(false)
		close(m.done)
	})
}

// closePeer closes the peer connection; pion makes repeated calls no-ops.
func (m *Muxer) closePeer() error {
	m.mu.Lock()
	pc := m.pc
	m.mu.Unlock()
	if pc == nil {
		return nil
	}
	return pc.Close()
}

// UpdateCodec replaces the codec of a track, e.g. new SPS/PPS after the
// source reconnected. The codec type must not change. Call it from the
// WritePacket goroutine.
func (m *Muxer) UpdateCodec(idx int8, c av.CodecData) error {
	t := m.tracks[idx]
	if t == nil {
		return nil
	}
	if c == nil || c.Type() != t.codec.Type() {
		return ErrCodecChanged
	}
	t.setCodec(c)
	return nil
}

// WritePacket sends one packet. Packets for unsupported or unnegotiated
// tracks, and all packets before the peer is connected, are dropped.
// Video starts at a key frame; audio waits for it so both start together.
// It returns an error only when the muxer is done.
func (m *Muxer) WritePacket(pkt av.Packet) error {
	select {
	case <-m.done:
		return m.Err()
	default:
	}
	t := m.tracks[pkt.Idx]
	if t == nil || len(pkt.Data) == 0 {
		return nil
	}
	if !m.live.Load() {
		// After a reconnect video restarts at a key frame too.
		m.videoStarted = false
		return nil
	}
	if t.video {
		frame, key := t.videoFrame(pkt)
		if !m.videoStarted {
			if !key {
				return nil
			}
			m.videoStarted = true
		}
		t.write(frame, pkt.Time)
	} else {
		if m.hasVideo && !m.videoStarted {
			return nil
		}
		t.write(pkt.Data, pkt.Time)
	}
	// Write errors are transient (a closing transport ends in Done).
	return nil
}
