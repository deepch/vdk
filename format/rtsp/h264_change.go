package rtsp

import (
	"bytes"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/utils/bits"
)

// h264PictureCodec snapshots the in-band pair at the first slice. Parameter sets
// may arrive separately, or together with the picture in a STAP-A.
func (s *Stream) h264PictureCodec() *h264parser.CodecData {
	if s.Sdp.MP2T {
		return nil
	}
	// Compare with the last picture in decode order, not the configuration
	// exposed to the caller. A -> B -> A can all be queued before B is read.
	prev := s.latestH264
	if prev == nil {
		active, ok := s.CodecData.(h264parser.CodecData)
		if !ok {
			return nil
		}
		prev = &active
	}
	if bytes.Equal(prev.SPS(), s.sps) && bytes.Equal(prev.PPS(), s.pps) {
		return prev
	}
	if cd := s.h264Pair(); cd != nil {
		return cd
	}
	return prev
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
	// entropy_coding_mode_flag, bottom_field_pic_order_in_frame_present_flag
	// and num_slice_groups_minus1 are mandatory, even without slice groups.
	if _, err := r.ReadBits(2); err != nil {
		return nil
	}
	if groups, err := r.ReadExponentialGolombCode(); err != nil || groups > 7 {
		return nil
	}
	return &cd
}

// Compare only at delivery. During discovery, the probe queue takes
// precedence over pictures still waiting in the per-stream queues.
func (c *Client) pendingH264(i int) *h264parser.CodecData {
	s := c.streams[i]
	var cd *h264parser.CodecData
	if len(c.probed) > 0 {
		if c.probed[0].stream != i {
			return nil
		}
		cd = c.probed[0].codec
	} else if len(s.out) > 0 {
		cd = s.out[0].codec
	}
	if cd != nil {
		active, ok := s.CodecData.(h264parser.CodecData)
		if !ok || !bytes.Equal(active.Record, cd.Record) {
			return cd
		}
	}
	return nil
}

func (c *Client) nextPacket(i int) (av.Packet, bool, error) {
	if c.stage != stageWaitCodecData && c.pendingH264(i) != nil {
		return av.Packet{}, false, ErrCodecDataChange
	}
	p, ok := c.popPacket(i)
	return p, ok, nil
}
