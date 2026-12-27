package webrtcv4

import (
	"bytes"
	"encoding/hex"
	"math/rand/v2"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

const (
	naluIDR = 5
	naluSPS = 7
	naluPPS = 8
	naluAUD = 9

	h265IRAPFirst = 16 // BLA_W_LP .. CRA_NUT are key frames
	h265IRAPLast  = 21
	h265VPS       = 32
	h265PPS       = 34
	h265AUD       = 35

	// rtpPayloadMTU keeps packets under pion's 1200 byte outbound MTU.
	rtpPayloadMTU = 1200 - 12

	defaultVideoStep = 40 * time.Millisecond // 25 fps
	defaultAudioStep = 20 * time.Millisecond
	// maxStep: a larger jump in pkt.Time is a discontinuity (source
	// reconnect, timestamp reset), not elapsed time.
	maxStep = 5 * time.Second
)

var startCode = []byte{0, 0, 0, 1}

// track is the state of one outgoing track. Only WritePacket uses it.
type track struct {
	codec   av.CodecData
	local   *webrtc.TrackLocalStaticRTP
	payload rtp.Payloader
	video   bool
	h265    bool
	clock   int64 // RTP clock rate

	// last parameter sets, from the codec or in-band: H264 SPS, PPS;
	// H265 VPS, SPS, PPS
	params [][]byte

	// RTP timeline: timestamp = baseTS + (pkt.Time - baseTime) * clock.
	started  bool
	baseTS   uint32
	baseTime time.Duration
	lastTime time.Duration
	lastTS   uint32
	step     time.Duration // last positive time step
	seq      uint16
	spurt    bool // next audio packet starts a talkspurt (RTP marker)
}

func newTrack(c av.CodecData) (*track, error) { return newTrackWithID(c, "vdk") }

func newTrackWithID(c av.CodecData, id string) (*track, error) {
	t := &track{codec: c, seq: uint16(rand.Uint32())}
	var capability webrtc.RTPCodecCapability
	switch c.Type() {
	case av.H264:
		t.video = true
		t.clock = 90000
		t.payload = &codecs.H264Payloader{}
		t.params = make([][]byte, 2)
		t.setCodec(c)
		// Ask for the source profile; pion falls back to any H264 the peer
		// offers. packetization-mode=1 allows FU-A.
		fmtp := "level-asymmetry-allowed=1;packetization-mode=1"
		if sps := t.params[0]; len(sps) >= 4 {
			fmtp += ";profile-level-id=" + hex.EncodeToString(sps[1:4])
		}
		capability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: fmtp}
	case av.H265:
		t.video = true
		t.h265 = true
		t.clock = 90000
		t.payload = &codecs.H265Payloader{}
		t.params = make([][]byte, 3)
		t.setCodec(c)
		capability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000}
	case av.PCM_ALAW:
		t.clock = 8000
		t.payload = &codecs.G711Payloader{}
		capability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}
	case av.PCM_MULAW:
		t.clock = 8000
		t.payload = &codecs.G711Payloader{}
		capability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}
	case av.OPUS:
		// WebRTC always signals Opus as 48 kHz stereo.
		t.clock = 48000
		t.payload = &codecs.OpusPayloader{}
		capability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	default:
		return nil, ErrNoTracks
	}
	kind := "audio"
	if t.video {
		kind = "video"
	}
	local, err := webrtc.NewTrackLocalStaticRTP(capability, kind, id)
	if err != nil {
		return nil, err
	}
	t.local = local
	return t, nil
}

// setCodec takes the parameter sets from H264 or H265 codec data.
func (t *track) setCodec(c av.CodecData) {
	t.codec = c
	var sets [][][]byte
	switch h := c.(type) {
	case h264parser.CodecData:
		sets = [][][]byte{h.RecordInfo.SPS, h.RecordInfo.PPS}
	case h265parser.CodecData:
		sets = [][][]byte{h.RecordInfo.VPS, h.RecordInfo.SPS, h.RecordInfo.PPS}
	}
	for i, set := range sets {
		if i < len(t.params) && len(set) > 0 && len(set[0]) > 0 {
			t.params[i] = set[0]
		}
	}
}

// timestamp maps pkt.Time to the RTP clock. Video packets with equal
// times share a timestamp and B-frames may step back; a jump of more than
// maxStep continues the timeline one frame later instead.
func (t *track) timestamp(pts time.Duration) uint32 {
	if !t.started {
		t.started = true
		t.baseTS = rand.Uint32()
		t.baseTime = pts
		t.lastTime = pts
		t.lastTS = t.baseTS
		t.spurt = true
		return t.baseTS
	}
	d := pts - t.lastTime
	if d > maxStep || d < -maxStep || (!t.video && d <= 0) {
		step := t.step
		if step == 0 {
			step = defaultAudioStep
			if t.video {
				step = defaultVideoStep
			}
		}
		t.baseTS = t.lastTS + uint32(ticks(step, t.clock))
		t.baseTime = pts
		t.spurt = true
	} else if d > 0 {
		t.step = d
	}
	t.lastTime = pts
	t.lastTS = t.baseTS + uint32(ticks(pts-t.baseTime, t.clock))
	return t.lastTS
}

// ticks converts a duration to RTP clock ticks without overflowing
// int64 on long-running streams.
func ticks(d time.Duration, clock int64) int64 {
	sec, rem := int64(d/time.Second), int64(d%time.Second)
	return sec*clock + rem*clock/int64(time.Second)
}

// write packetizes one frame. For video the marker bit ends the frame;
// for audio it starts a talkspurt (RFC 3551).
func (t *track) write(frame []byte, pts time.Duration) {
	ts := t.timestamp(pts)
	payloads := t.payload.Payload(rtpPayloadMTU, frame)
	for i, p := range payloads {
		t.seq++
		marker := i == len(payloads)-1
		if !t.video {
			marker, t.spurt = t.spurt, false
		}
		_ = t.local.WriteRTP(&rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				Marker:         marker,
				SequenceNumber: t.seq,
				Timestamp:      ts,
			},
			Payload: p,
		})
	}
}

// nalType returns the NAL unit type of an H264 or H265 NAL unit.
func (t *track) nalType(n []byte) byte {
	if t.h265 {
		return n[0] >> 1 & 0x3f
	}
	return n[0] & 0x1f
}

// paramIndex returns where a parameter set goes in t.params, or -1.
func (t *track) paramIndex(typ byte) int {
	if t.h265 {
		if typ >= h265VPS && typ <= h265PPS {
			return int(typ - h265VPS)
		}
		return -1
	}
	switch typ {
	case naluSPS:
		return 0
	case naluPPS:
		return 1
	}
	return -1
}

func (t *track) isKeyNAL(typ byte) bool {
	if t.h265 {
		return typ >= h265IRAPFirst && typ <= h265IRAPLast
	}
	return typ == naluIDR
}

func (t *track) isAUD(typ byte) bool {
	if t.h265 {
		return typ == h265AUD
	}
	return typ == naluAUD
}

// videoFrame converts an AVCC or Annex B access unit into Annex B,
// putting the parameter sets (H264 SPS, PPS; H265 VPS, SPS, PPS) in front
// of a key frame that lacks any of them. It reports whether the access
// unit is a key frame.
func (t *track) videoFrame(pkt av.Packet) (frame []byte, key bool) {
	nalus, _ := h264parser.SplitNALUs(pkt.Data)
	key = pkt.IsKeyFrame
	have := make([]bool, len(t.params))
	size := 0
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		typ := t.nalType(n)
		if t.isKeyNAL(typ) {
			key = true
		}
		if i := t.paramIndex(typ); i >= 0 {
			have[i] = true
			if !bytes.Equal(t.params[i], n) {
				t.params[i] = bytes.Clone(n)
			}
		}
		size += len(startCode) + len(n)
	}
	missing, ready := false, true
	for i, p := range t.params {
		missing = missing || !have[i]
		ready = ready && len(p) > 0
	}
	prefix := key && missing && ready
	if prefix {
		for _, p := range t.params {
			size += len(startCode) + len(p)
		}
	}
	frame = make([]byte, 0, size)
	if prefix {
		for _, p := range t.params {
			frame = append(frame, startCode...)
			frame = append(frame, p...)
		}
	}
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		typ := t.nalType(n)
		if t.isAUD(typ) {
			continue // nothing a WebRTC decoder needs
		}
		if prefix && t.paramIndex(typ) >= 0 {
			continue // already sent in front
		}
		frame = append(frame, startCode...)
		frame = append(frame, n...)
	}
	return frame, key
}
