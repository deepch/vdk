package rtsp

import (
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/ts"
	"github.com/deepch/vdk/format/ts/tsio"
)

// MPEG-TS over RTP (RFC 2250, payload type 33): each RTP payload carries
// whole 188-byte TS packets. The H.264 video of the transport stream
// becomes this stream; other elementary streams in it, such as AAC audio,
// are dropped. The codec data comes from the in-band SPS and PPS.

// useMP2T switches the stream to MPEG-TS depacketization.
func (self *Stream) useMP2T() {
	if self.client != nil && self.client.MP2TDecodeTime {
		self.pes = &timedMP2T{}
	} else {
		self.mp2t = ts.NewDemuxer(nil)
		self.mp2t.AnnexB = true
	}
	self.Sdp.Type = av.H264
	self.Sdp.TimeScale = 90000
}

// handleMP2TPayload demuxes one RTP payload and queues the H.264 access
// units it completes.
func (self *Stream) handleMP2TPayload(payload []byte) error {
	err := self.mp2t.Feed(payload)
	for {
		pkt, streamType, ok := self.mp2t.Pop()
		if !ok {
			break
		}
		if streamType != tsio.ElementaryStreamTypeH264 || len(pkt.Data) < 4 {
			continue
		}
		// AnnexB mode: a 4-byte length, then the PES payload in Annex B.
		nalus, _ := h264parser.SplitNALUs(pkt.Data[4:])
		ts := ptsTicks(pkt.Time + pkt.CompositionTime)
		self.auTS = ts
		for _, nalu := range nalus {
			if len(nalu) < 2 {
				continue
			}
			if herr := self.handleH264Payload(ts, nalu); herr != nil && err == nil {
				err = herr
			}
		}
		self.flushAU()
	}
	return err
}

// ptsTicks converts a PES time back to its 90 kHz clock, truncated to 32
// bits like an RTP timestamp.
func ptsTicks(t time.Duration) uint32 {
	sec, rem := int64(t/time.Second), int64(t%time.Second)
	return uint32(sec*90000 + rem*90000/int64(time.Second))
}
