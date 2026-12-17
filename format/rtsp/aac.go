package rtsp

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"
)

// RFC 3640 AAC-hbr repeats the full AU size and index on each fragment.
// Keep at most one AU per stream, bounded by the 13-bit size field.
type aacFragmentState struct {
	ts, ssrc     uint32
	next, header uint16
	data         []byte
	duration     time.Duration
}

// handleAACPayload accepts complete or fragmented AAC-hbr access units.
// Assume the usual 13/3/3 layout when SDP omits the header widths.
func (s *Stream) handleAACPayload(ts uint32, seq uint16, ssrc uint32, marker bool, payload []byte, duration time.Duration) error {
	// Only a valid unfinished fragment carries state into the next packet.
	partial := s.aacPartial
	s.aacPartial = aacFragmentState{}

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
	// caller skips RTP errors.
	// Stream.time unwraps signed 32-bit differences. Check every gap
	// before emitting the first AU so one aggregate uses a single step.
	step := uint64(s.aacStep)
	total := 0
	for i := 0; i < len(headers); i += 2 {
		size := int(binary.BigEndian.Uint16(headers[i:]) >> 3)
		if size == 0 {
			return fmt.Errorf("rtp: empty AAC AU")
		}
		total += size
		if i != 0 && (1+uint64(headers[i+1]&7))*step > math.MaxInt32 {
			duration = 0
		}
	}
	if len(headers) == 2 && len(data) > 0 && len(data) < total {
		header := binary.BigEndian.Uint16(headers)
		if partial.data == nil || partial.ts != ts || partial.ssrc != ssrc {
			if marker {
				return nil // Lost the beginning of this AU.
			}
			partial = aacFragmentState{ts: ts, ssrc: ssrc, header: header, duration: duration, data: make([]byte, 0, total)}
		} else if partial.next != seq || partial.header != header {
			return nil
		}
		if duration != partial.duration {
			partial.duration = 0
		}
		size := len(partial.data) + len(data)
		if size > total || marker != (size == total) {
			return nil
		}
		partial.data = append(partial.data, data...)
		if marker {
			s.out = append(s.out, frame{data: partial.data, ts: ts, duration: partial.duration})
		} else {
			partial.next = seq + 1
			s.aacPartial = partial
		}
		return nil
	}
	if total != len(data) {
		return fmt.Errorf("rtp: AAC AU sizes total %d, payload has %d bytes", total, len(data))
	}

	if step == 0 || duration == 0 {
		step = 1024 // Preserve the legacy timestamp spacing when timing is unknown.
	}
	for i := 0; i < len(headers); i += 2 {
		h := binary.BigEndian.Uint16(headers[i:])
		// The RTP timestamp belongs to the first AU regardless of its index.
		// Later headers encode the number of skipped AUs as AU-Index-delta.
		if i != 0 {
			ts += uint32((1 + uint64(h&7)) * step)
		}
		size := int(h >> 3)
		s.out = append(s.out, frame{data: append([]byte(nil), data[:size]...), ts: ts, duration: duration})
		data = data[size:]
	}
	return nil
}
