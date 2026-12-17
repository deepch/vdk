package webrtc

import (
	"encoding/hex"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/webrtc/v3"
	"github.com/pion/webrtc/v3/pkg/media"
)

// h264Profiles are the H.264 profile-level-ids the muxer answers with:
// Constrained Baseline (42e01f), Baseline, Main, High, and Constrained
// High (640c1f), the profile Safari offers first and which pion's default
// codecs leave out. The stream is sent as it comes from the source; the
// level part is not negotiated (level-asymmetry-allowed).
var h264Profiles = []string{"42e01f", "42001f", "4d001f", "640c1f", "64001f"}

// registerCodecs registers what the muxer sends: H.264 with
// packetization-mode=1 only, and Opus, PCMU and PCMA. pion packetizes
// frames larger than the MTU as FU-A, which packetization-mode=0 does not
// allow, so a mode 0 payload type (pion's defaults have them, and a track
// without fmtp could be bound to one) must not be negotiated.
func registerCodecs(m *webrtc.MediaEngine) error {
	feedback := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	for i, profile := range h264Profiles {
		if err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + profile,
				RTCPFeedback: feedback,
			},
			PayloadType: webrtc.PayloadType(102 + 2*i),
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return err
		}
	}
	for _, c := range []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}, PayloadType: 111},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, PayloadType: 0},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8},
	} {
		if err := m.RegisterCodec(c, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	}
	return nil
}

// h264Capability asks for the profile of the source SPS with
// packetization-mode=1; when the browser did not offer that profile
// (Safari offers 640c1f and 42e01f), pion takes the first H.264 payload
// type negotiated, which registerCodecs keeps to mode 1.
func h264Capability(cd av.CodecData) webrtc.RTPCodecCapability {
	fmtp := "level-asymmetry-allowed=1;packetization-mode=1"
	if c, ok := cd.(h264parser.CodecData); ok {
		if sps := c.SPS(); len(sps) >= 4 {
			fmtp += ";profile-level-id=" + hex.EncodeToString(sps[1:4])
		}
	}
	return webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: fmtp}
}

var startCode = []byte{0, 0, 0, 1}

// h264Sample takes the next H.264 packet and returns the previous frame as
// one sample, or ok false when there is none yet.
//
// pion gives every sample its own RTP timestamp (the sum of the durations
// before it) and sets the marker bit on its last packet. Before, every NAL
// unit was a sample of the packet's duration: the NAL units of one frame
// (and the slices of a frame, which the RTSP client sends as packets with
// the same time) went out with different timestamps and a marker after
// each, and a WebRTC receiver assembles a frame from the packets of one
// timestamp up to the marker, so it got broken frames. Now a frame is held
// back until the next packet: packets with its time are added to it, and
// it lasts until the next frame starts. SPS and PPS go in front of each
// key frame that does not carry them, access unit delimiters are dropped.
func (s *Stream) h264Sample(pkt av.Packet) (sample media.Sample, ok bool) {
	prev := s.pending
	if prev != nil && pkt.Time == prev.Time {
		prev.Data = append(prev.Data, pkt.Data...)
		prev.IsKeyFrame = prev.IsKeyFrame || pkt.IsKeyFrame
		return
	}
	held := pkt
	held.Data = append([]byte(nil), pkt.Data...) // the caller may reuse its buffer
	s.pending = &held
	if prev == nil {
		return
	}
	dur := pkt.Time - prev.Time
	if dur <= 0 {
		dur = prev.Duration
	}
	if dur <= 0 {
		dur = s.lastDur
	}
	s.lastDur = dur
	codec, _ := s.codec.(h264parser.CodecData)
	return media.Sample{Data: h264Frame(prev.Data, codec), Duration: dur}, true
}

// h264Frame returns the NAL units of an AVCC or Annex B access unit in
// Annex B, with SPS and PPS of codec in front of an IDR when the access
// unit has none, and without access unit delimiters.
func h264Frame(data []byte, codec h264parser.CodecData) []byte {
	nalus, _ := h264parser.SplitNALUs(data)
	var idr, sps, pps bool
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch n[0] & 0x1f {
		case h264parser.NALU_SPS:
			sps = true
		case h264parser.NALU_PPS:
			pps = true
		case 5:
			idr = true
		}
	}
	var frame []byte
	if idr && (!sps || !pps) && len(codec.RecordInfo.SPS) > 0 && len(codec.RecordInfo.PPS) > 0 {
		for _, p := range [][]byte{codec.SPS(), codec.PPS()} {
			frame = append(frame, startCode...)
			frame = append(frame, p...)
		}
	}
	for _, n := range nalus {
		if len(n) == 0 || n[0]&0x1f == 9 || (idr && (!sps || !pps) && len(frame) > 0 && isParam(n)) {
			continue
		}
		frame = append(frame, startCode...)
		frame = append(frame, n...)
	}
	return frame
}

func isParam(n []byte) bool {
	t := n[0] & 0x1f
	return t == h264parser.NALU_SPS || t == h264parser.NALU_PPS
}
