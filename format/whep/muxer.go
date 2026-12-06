// Package whep plays av streams to WHEP viewers (WebRTC-HTTP Egress
// Protocol, draft-ietf-wish-whep): a browser or player POSTs an SDP offer
// over plain HTTP, gets 201 Created with the SDP answer and a Location,
// and DELETEs that Location to hang up. No websocket and no data channel.
//
// Server is the HTTP endpoint. Muxer is one viewer, in the shape of
// format/webrtcv3: NewMuxer, WriteHeader with the offer, WritePacket,
// Close. Media goes one way, server to viewer. Video is H264; audio is
// PCMA, PCMU (8 kHz mono) or Opus. Other codecs are skipped, so a camera
// with AAC audio plays as video only.
//
// ICE is non-trickle: the answer carries the candidates gathered within
// Options.GatherTimeout. STUN stun:stun.l.google.com:19302 is used unless
// Options.NoDefaultSTUN is set; STUN and TURN servers of the caller are
// added to it.
//
// The WebRTC transport is format/webrtcv4.
package whep

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/webrtcv4"
)

// DefaultSTUN is the STUN server used unless Options.NoDefaultSTUN is set.
const DefaultSTUN = "stun:stun.l.google.com:19302"

// DefaultGatherTimeout bounds the wait for ICE candidates before the
// answer is sent. Gathering usually completes sooner.
const DefaultGatherTimeout = 2 * time.Second

// Errors.
var (
	ErrNoTracks = errors.New("whep: no codec to send (need H264, PCMA, PCMU or Opus in the stream and in the offer)")
	ErrClosed   = webrtcv4.ErrClosed
)

// Options configure the WebRTC side of a viewer. The zero value uses the
// default STUN server and any UDP port.
type Options struct {
	// ICEServers are extra STUN or TURN URLs, e.g.
	// "turn:turn.example.com:3478?transport=udp".
	ICEServers []string
	// ICEUsername and ICECredential authenticate to the TURN servers.
	ICEUsername   string
	ICECredential string
	// NoDefaultSTUN leaves out DefaultSTUN, e.g. on a LAN without
	// internet access.
	NoDefaultSTUN bool

	// ICECandidates are the public IPs of a 1:1 NAT, announced instead of
	// the local host addresses.
	ICECandidates []string

	// PortMin and PortMax limit the local UDP ports (both inclusive).
	PortMin, PortMax uint16

	// GatherTimeout bounds the wait for ICE candidates. Default
	// DefaultGatherTimeout.
	GatherTimeout time.Duration
	// ConnectTimeout closes a viewer that does not connect in time.
	// Default 30s.
	ConnectTimeout time.Duration
}

// iceServers returns the STUN/TURN URLs in use.
func (o Options) iceServers() []string {
	var urls []string
	if !o.NoDefaultSTUN {
		urls = append(urls, DefaultSTUN)
	}
	for _, u := range o.ICEServers {
		if u != "" && u != DefaultSTUN {
			urls = append(urls, u)
		}
	}
	return urls
}

// Supported reports whether WHEP sends the codec: H264, Opus, or 8 kHz
// mono PCMA/PCMU.
func Supported(c av.CodecData) bool {
	if c == nil {
		return false
	}
	switch c.Type() {
	case av.H264, av.OPUS:
		return true
	case av.PCM_ALAW, av.PCM_MULAW:
		return webrtcv4.Supported(c)
	}
	return false
}

// Muxer sends one stream to one viewer. Call WriteHeader (or Answer)
// once, then WritePacket from one goroutine until it returns an error or
// Done fires. Packets sent before the viewer is connected are dropped;
// video starts at a key frame.
type Muxer struct {
	m *webrtcv4.Muxer
}

// NewMuxer creates a viewer. No network resources are used until
// WriteHeader.
func NewMuxer(opts Options) *Muxer {
	gather := opts.GatherTimeout
	if gather == 0 {
		gather = DefaultGatherTimeout
	}
	return &Muxer{m: webrtcv4.NewMuxer(webrtcv4.Options{
		ICEServers:     opts.iceServers(),
		ICEUsername:    opts.ICEUsername,
		ICECredential:  opts.ICECredential,
		ICECandidates:  opts.ICECandidates,
		PortMin:        opts.PortMin,
		PortMax:        opts.PortMax,
		GatherTimeout:  gather,
		ConnectTimeout: opts.ConnectTimeout,
	})}
}

// WriteHeader takes the viewer's SDP offer (raw, not base64) and returns
// the SDP answer. Codecs that WHEP does not send keep their index but are
// skipped. On error the muxer is closed.
func (m *Muxer) WriteHeader(codecs []av.CodecData, offer string) (answer string, err error) {
	return m.Answer(context.Background(), codecs, offer)
}

// Answer is WriteHeader with a context, e.g. the HTTP request's.
func (m *Muxer) Answer(ctx context.Context, codecs []av.CodecData, offer string) (string, error) {
	send := make([]av.CodecData, len(codecs))
	for i, c := range codecs {
		if Supported(c) {
			send[i] = c
		}
	}
	answer, err := m.m.Answer(ctx, send, offer)
	if errors.Is(err, webrtcv4.ErrNoTracks) {
		err = ErrNoTracks
	}
	return inactiveUnused(answer), err
}

// inactiveUnused marks the answer's media sections that carry no track
// (no a=msid) as inactive. pion answers an offered recvonly section it has
// no track for with sendonly, so a player would wait for media that never
// comes, e.g. audio from a camera without a WHEP codec. Nothing is sent on
// these sections either way.
func inactiveUnused(sdp string) string {
	if sdp == "" {
		return sdp
	}
	eol := "\r\n"
	if !strings.Contains(sdp, eol) {
		eol = "\n"
	}
	sections := strings.Split(sdp, eol+"m=")
	for i := 1; i < len(sections); i++ {
		sec := sections[i]
		if strings.HasPrefix(sec, "application") || strings.Contains(sec, eol+"a=msid:") {
			continue
		}
		lines := strings.Split(sec, eol)
		for j, l := range lines {
			if l == "a=sendonly" || l == "a=sendrecv" {
				lines[j] = "a=inactive"
			}
		}
		sections[i] = strings.Join(lines, eol)
	}
	return strings.Join(sections, eol+"m=")
}

// WritePacket sends one packet. It returns an error only when the viewer
// is gone.
func (m *Muxer) WritePacket(pkt av.Packet) error { return m.m.WritePacket(pkt) }

// UpdateCodec replaces the codec of a stream, e.g. new SPS/PPS after the
// source reconnected. Call it from the WritePacket goroutine.
func (m *Muxer) UpdateCodec(idx int8, c av.CodecData) error { return m.m.UpdateCodec(idx, c) }

// Connected is closed once media can flow to the viewer.
func (m *Muxer) Connected() <-chan struct{} { return m.m.Connected() }

// Done is closed when the viewer is gone or Close was called.
func (m *Muxer) Done() <-chan struct{} { return m.m.Done() }

// Err returns why the muxer is done, or nil while it runs.
func (m *Muxer) Err() error { return m.m.Err() }

// Close hangs up. It is safe to call more than once.
func (m *Muxer) Close() error { return m.m.Close() }
