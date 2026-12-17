package rtsp

import (
	"bytes"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/utils/bits"
)

// h264Update snapshots the in-band pair at the first slice. Parameter sets
// may arrive separately, or together with the picture in a STAP-A.
func (s *Stream) h264Update() *h264parser.CodecData {
	active, ok := s.CodecData.(h264parser.CodecData)
	if !ok || s.Sdp.MP2T || (!s.spsChanged && !s.ppsChanged) {
		return nil
	}
	if bytes.Equal(active.SPS(), s.sps) && bytes.Equal(active.PPS(), s.pps) {
		s.clearCodecDataChange()
		return nil
	}
	return s.h264Pair()
}

func (s *Stream) h264Pair() *h264parser.CodecData {
	// The AVC constructor indexes the SPS header and parses only the SPS.
	// Check the PPS identifiers as well, so unrelated sets cannot form a pair.
	if len(s.sps) < 5 || len(s.pps) < 4 || len(s.sps) > 65535 || len(s.pps) > 65535 || s.sps[0]&0x9f != 7 || s.pps[0]&0x9f != 8 {
		return nil
	}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(s.sps, s.pps)
	if err != nil || cd.SPSInfo.Id > 31 {
		return nil
	}
	r := bits.GolombBitReader{R: bytes.NewReader(h264parser.RemoveH264orH265EmulationBytes(s.pps[1:]))}
	if id, err := r.ReadExponentialGolombCode(); err != nil || id > 255 {
		return nil
	}
	if ref, err := r.ReadExponentialGolombCode(); err != nil || ref != cd.SPSInfo.Id {
		return nil
	}
	return &cd
}

// A codec transition belongs to the queued picture, not to the next RTP
// packet. Leave that picture in place for HandleCodecDataChange's client.
func (c *Client) nextPacket(i int) (av.Packet, bool, error) {
	s := c.streams[i]
	if len(s.out) > 0 && s.out[0].update != nil {
		// A timestamp boundary and marker can queue two pictures at once.
		if active, ok := s.CodecData.(h264parser.CodecData); ok && bytes.Equal(active.Record, s.out[0].update.Record) {
			s.out[0].update = nil
		} else {
			return av.Packet{}, false, ErrCodecDataChange
		}
	}
	p, ok := c.popPacket(i)
	return p, ok, nil
}
