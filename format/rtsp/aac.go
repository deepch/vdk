package rtsp

import (
	"encoding/binary"
	"fmt"
)

// handleAACPayload accepts complete RFC 3640 AAC-hbr access units.
// Assume the usual 13/3/3 layout when SDP omits the header widths.
func (s *Stream) handleAACPayload(ts uint32, payload []byte) error {
	if (s.Sdp.SizeLength != 0 && s.Sdp.SizeLength != 13) || (s.Sdp.IndexLength != 0 && s.Sdp.IndexLength != 3) {
		return fmt.Errorf("rtp: unsupported AAC AU header widths %d/%d", s.Sdp.SizeLength, s.Sdp.IndexLength)
	}
	if len(payload) < 2 {
		return fmt.Errorf("rtp: missing AAC AU headers length")
	}
	bits := int(binary.BigEndian.Uint16(payload))
	if bits == 0 || bits%16 != 0 || bits/8 > len(payload)-2 {
		return fmt.Errorf("rtp: invalid AAC AU headers length %d", bits)
	}
	headers, data := payload[2:2+bits/8], payload[2+bits/8:]

	// Validate the entire packet before queueing anything, even when the
	// caller skips RTP errors. Fragmented AUs are not supported.
	total := 0
	for i := 0; i < len(headers); i += 2 {
		size := int(binary.BigEndian.Uint16(headers[i:]) >> 3)
		if size == 0 {
			return fmt.Errorf("rtp: empty AAC AU")
		}
		total += size
	}
	if total != len(data) {
		return fmt.Errorf("rtp: AAC AU sizes total %d, payload has %d bytes", total, len(data))
	}

	for i := 0; i < len(headers); i += 2 {
		h := binary.BigEndian.Uint16(headers[i:])
		// The RTP timestamp belongs to the first AU regardless of its index.
		// Later headers encode the number of skipped AUs as AU-Index-delta.
		if i != 0 {
			ts += (1 + uint32(h&7)) * 1024
		}
		size := int(h >> 3)
		s.out = append(s.out, frame{data: append([]byte(nil), data[:size]...), ts: ts})
		data = data[size:]
	}
	return nil
}
