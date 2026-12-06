package rtsp

import (
	"bytes"
	"fmt"

	"github.com/deepch/vdk/codec/h265parser"
)

// H.265 NAL unit types (ITU-T H.265 table 7-1, RFC 7798).
const (
	h265IRAPFirst = 16 // BLA_W_LP .. CRA_NUT are key frames
	h265IRAPLast  = 21
	h265VPS       = 32
	h265SPS       = 33
	h265PPS       = 34
	h265AP        = 48 // aggregation packet
	h265FU        = 49 // fragmentation unit
)

// handleH265Payload depacketizes one RTP payload (RFC 7798) into the
// access unit being assembled. DONL fields are not supported
// (sprop-max-don-diff=0, as cameras send).
func (self *Stream) handleH265Payload(packet []byte) (err error) {
	if len(packet) < 3 {
		return fmt.Errorf("rtp: h265 packet too short")
	}
	typ := packet[0] >> 1 & 0x3f
	switch {
	case typ <= 31: // VCL: one slice segment of the picture
		if typ >= h265IRAPFirst && typ <= h265IRAPLast {
			self.auKey = true
		}
		self.au = append(self.au, append([]byte(nil), packet...))

	case typ == h265VPS:
		self.setParam(&self.vps, packet, nil)
	case typ == h265SPS:
		self.setParam(&self.sps, packet, &self.spsChanged)
	case typ == h265PPS:
		self.setParam(&self.pps, packet, &self.ppsChanged)

	case typ == h265AP:
		packet = packet[2:]
		for len(packet) >= 2 {
			size := int(packet[0])<<8 | int(packet[1])
			if size == 0 || size+2 > len(packet) {
				break
			}
			if err = self.handleH265Payload(packet[2 : size+2]); err != nil {
				return
			}
			packet = packet[size+2:]
		}

	case typ == h265FU:
		fu := packet[2]
		if fu&0x80 != 0 { // start: rebuild the NAL unit header
			self.fuStarted = true
			self.fuBuffer = []byte{packet[0]&0x81 | (fu&0x3f)<<1, packet[1]}
		}
		if self.fuStarted {
			self.fuBuffer = append(self.fuBuffer, packet[3:]...)
			if fu&0x40 != 0 { // end
				self.fuStarted = false
				return self.handleH265Payload(self.fuBuffer)
			}
		}

	default:
		// AUD, SEI and others carry nothing a player needs.
	}
	return
}

// setParam stores a parameter set. The first complete set builds the
// codec data; a later different one marks a codec change.
func (self *Stream) setParam(dst *[]byte, nalu []byte, changed *bool) {
	switch {
	case len(*dst) == 0:
		*dst = append([]byte(nil), nalu...)
		if self.CodecData == nil {
			self.makeCodecData()
		}
	case !bytes.Equal(*dst, nalu):
		*dst = append([]byte(nil), nalu...)
		if changed != nil {
			*changed = true
		}
	}
}

// makeH265CodecData builds codec data from the SDP or in-band parameter
// sets.
func (self *Stream) makeH265CodecData() (err error) {
	media := self.Sdp
	for _, nalu := range [][]byte{media.SpropVPS, media.SpropSPS, media.SpropPPS} {
		if len(nalu) > 2 && self.CodecData == nil {
			typ := nalu[0] >> 1 & 0x3f
			switch typ {
			case h265VPS:
				if len(self.vps) == 0 {
					self.vps = append([]byte(nil), nalu...)
				}
			case h265SPS:
				if len(self.sps) == 0 {
					self.sps = append([]byte(nil), nalu...)
				}
			case h265PPS:
				if len(self.pps) == 0 {
					self.pps = append([]byte(nil), nalu...)
				}
			}
		}
	}
	if len(self.vps) == 0 || len(self.sps) == 0 || len(self.pps) == 0 {
		return fmt.Errorf("rtsp: missing h265 vps, sps or pps")
	}
	if self.CodecData, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(self.vps, self.sps, self.pps); err != nil {
		self.CodecData = nil
		return fmt.Errorf("rtsp: h265 parameter sets invalid: %s", err)
	}
	return nil
}
