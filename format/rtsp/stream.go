package rtsp

import (
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
	"github.com/deepch/vdk/format/ts"
)

type Stream struct {
	av.CodecData
	Sdp    sdp.Media
	client *Client

	// h264 and h265
	fuStarted    bool
	fuNextSeq    uint16 // H264 FU-A only
	haveAUSource bool
	auSSRC       uint32 // H.264 source of pending slices, fragments or damage
	fuBuffer     []byte
	vps          []byte // h265 only
	sps          []byte
	pps          []byte
	spsChanged   bool
	ppsChanged   bool

	// MPEG-TS payload (RFC 2250): demuxes the H.264 video out of it
	mp2t *ts.Demuxer
	pes  *timedMP2T

	// 1<<32|SSRC of the last RTP packet, 0 before the first one; shared by
	// the copies HandleCodecDataChange makes
	ssrc *atomic.Uint64

	// set when the codec cannot be depacketized; such a stream is not set up
	unsupported  bool
	aacConfigErr error
	aacDuration  time.Duration // one complete AU, independent of AU-Index-delta
	aacStep      uint32        // exact RTP ticks per AU, zero if unknown
	aacPartial   aacFragmentState

	// H.264/H.265 access unit being assembled: every slice NAL unit of one
	// picture, which share an RTP timestamp. It is complete at the RTP
	// marker bit or when the timestamp changes.
	latestH264 *h264parser.CodecData // last queued picture, possibly ahead of CodecData
	auCodec    *h264parser.CodecData
	au         [][]byte
	auTS       uint32
	auKey      bool
	auDamaged  bool // H.264 payload error, discard slices until the timestamp changes

	// frames ready to be returned by ReadPacket, oldest first
	out []frame

	// RTP timeline, unwrapped past the 32-bit overflow
	haveTS bool
	lastTS uint32
	extTS  int64
}

// frame owns its RTP timestamp or its original MP2T PES timestamps.
type frame struct {
	codec    *h264parser.CodecData
	pes      *pesStamp
	data     []byte
	ts       uint32
	key      bool
	duration time.Duration
}

// time converts an RTP timestamp to a time since the first packet of
// the stream. It is the presentation time: with B-frames it goes back a
// little. 32-bit wrap-around is unwrapped.
func (self *Stream) time(ts uint32) time.Duration {
	if !self.haveTS {
		self.haveTS = true
		self.lastTS = ts
	}
	self.extTS += int64(int32(ts - self.lastTS))
	self.lastTS = ts
	// Split seconds and remainder so long sessions do not overflow.
	rate := int64(self.timeScale())
	sec, rem := self.extTS/rate, self.extTS%rate
	return time.Duration(sec)*time.Second + time.Duration(rem)*time.Second/time.Duration(rate)
}

// flushAU queues the access unit being assembled as one AVCC packet.
func (self *Stream) flushAU() {
	self.flushTimedAU(nil)
}

func (self *Stream) flushTimedAU(stamp *pesStamp) {
	if len(self.au) == 0 {
		return
	}
	size := 0
	for _, nalu := range self.au {
		size += 4 + len(nalu)
	}
	b := make([]byte, 0, size)
	for _, nalu := range self.au {
		n := len(nalu)
		b = append(b, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		b = append(b, nalu...)
	}
	self.out = append(self.out, frame{codec: self.auCodec, data: b, ts: self.auTS, key: self.auKey, pes: stamp})
	self.latestH264 = self.auCodec
	self.auCodec = nil
	self.au = self.au[:0]
	self.auKey = false
}

// handleNewSource validates a new source in isolation. Keep completed frames
// queued and only replace the pending assembly after successful parsing.
func (stream *Stream) handleNewSource(p []byte) error {
	candidate := *stream
	candidate.resetAssembly()
	candidate.latestH264 = nil
	if cd, ok := stream.CodecData.(h264parser.CodecData); ok && !stream.Sdp.MP2T {
		candidate.sps, candidate.pps = cd.SPS(), cd.PPS()
		candidate.clearCodecDataChange()
	} else if stream.Sdp.Type == av.H264 && !stream.Sdp.MP2T {
		candidate.sps, candidate.pps = nil, nil
	}
	if err := candidate.depacketizeRTP(p); err != nil {
		return err
	}
	// Keep the shared SSRC pointer and transport configuration immutable.
	stream.CodecData = candidate.CodecData
	stream.vps, stream.sps, stream.pps = candidate.vps, candidate.sps, candidate.pps
	stream.spsChanged, stream.ppsChanged = candidate.spsChanged, candidate.ppsChanged
	stream.fuStarted, stream.fuBuffer = candidate.fuStarted, candidate.fuBuffer
	stream.fuNextSeq, stream.auSSRC = candidate.fuNextSeq, candidate.auSSRC
	stream.haveAUSource = candidate.haveAUSource
	stream.latestH264 = candidate.latestH264
	stream.auCodec = candidate.auCodec
	stream.auDamaged = candidate.auDamaged
	stream.au, stream.auTS, stream.auKey = candidate.au, candidate.auTS, candidate.auKey
	stream.aacPartial = candidate.aacPartial
	stream.out = append(stream.out, candidate.out...)
	return nil
}
