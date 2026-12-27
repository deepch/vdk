package rtsp

import (
	"bytes"
	"time"

	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/ts/tsio"
	"github.com/deepch/vdk/utils/bits/pio"
)

// Keep the original fields with the queued picture. A later PES in the
// same RTP packet may already belong to a different clock epoch.
type pesStamp struct {
	pid      uint16
	flags    byte
	pts, dts int64
	reset    bool
}

type pesClock struct {
	pid           uint16
	last, elapsed int64
}

func signed33(v int64) int64 { return v << 31 >> 31 }

func pesDuration(ticks int64) time.Duration {
	return time.Duration(ticks/90000)*time.Second + time.Duration(ticks%90000)*time.Second/90000
}

func (c *pesClock) times(s pesStamp) (time.Duration, time.Duration) {
	dts := s.dts
	if s.flags == 2 {
		dts = s.pts
	}
	if c.pid != s.pid || s.reset {
		*c = pesClock{pid: s.pid}
	} else {
		c.elapsed += signed33(dts - c.last)
	}
	c.last = dts
	return pesDuration(c.elapsed), pesDuration(signed33(s.pts - dts))
}

type timedMP2T struct {
	clock             pesClock
	haveRTP           bool
	seq               uint16
	ssrc              uint32
	pmt, pid          uint16
	cc                byte
	reset             bool
	previous, current []byte
}

func (m *timedMP2T) discard() {
	m.previous, m.current = nil, nil
}

// Select the first AVC PID in a single-program, static stream. Do not feed
// video to the legacy TS packet queue, which cannot represent absent DTS.
func (m *timedMP2T) table(pid uint16, b []byte) {
	id, _, h, n, err := tsio.ParsePSI(b)
	if err != nil || h+n+4 > len(b) {
		return
	}
	data := b[h : h+n]
	switch {
	case pid == 0 && id == tsio.TableIdPAT && m.pmt == 0:
		var pat tsio.PAT
		if _, err := pat.Unmarshal(data); err == nil {
			for _, e := range pat.Entries {
				if e.ProgramNumber != 0 {
					m.pmt = e.ProgramMapPID
					return
				}
			}
		}
	case pid == m.pmt && pid != 0 && id == tsio.TableIdPMT:
		var pmt tsio.PMT
		if _, err := pmt.Unmarshal(data); err == nil {
			for _, e := range pmt.ElementaryStreamInfos {
				if e.StreamType == tsio.ElementaryStreamTypeH264 {
					m.pid = e.ElementaryPID
					return
				}
			}
		}
	}
}

func (s *Stream) handleTimedMP2T(seq uint16, ssrc uint32, b []byte) error {
	m := s.pes
	if m.haveRTP && ssrc != m.ssrc {
		*m = timedMP2T{clock: m.clock, reset: true}
	} else if m.haveRTP && seq != m.seq+1 {
		m.discard()
	}
	m.haveRTP, m.seq, m.ssrc = true, seq, ssrc
	if len(b)%188 != 0 {
		m.discard()
		return nil
	}
	for ; len(b) > 0; b = b[188:] {
		if err := s.timedTS(b[:188]); err != nil {
			m.discard()
			return err
		}
	}
	return nil
}

func (s *Stream) timedTS(b []byte) error {
	m := s.pes
	pid, start, _, h, err := tsio.ParseTSHeader(b)
	if err != nil {
		m.discard()
		return nil
	}
	if m.pid != 0 && pid != m.pid {
		return nil
	}
	if h > 188 || b[1]&0x80 != 0 || b[3]&0xc0 != 0 || b[3]&0x30 == 0 {
		m.discard()
		return nil
	}
	if m.pid == 0 {
		if start && b[3]&0x10 != 0 {
			m.table(pid, b[h:])
		}
		return nil
	}
	if h > 5 && b[5]&0x80 != 0 {
		m.discard()
		m.reset = true
	}
	if b[3]&0x10 == 0 {
		return nil
	}
	cc := b[3] & 15
	if cc != (m.cc+1)&15 {
		m.discard()
	}
	m.cc = cc
	if start {
		m.previous, m.current = m.current, make([]byte, 0, 4096)
	}
	if m.current == nil {
		return nil
	}
	if len(m.current)+188-h > 16<<20 {
		m.discard()
		return nil
	}
	m.current = append(m.current, b[h:]...)
	// Wait for the next AUD, including across split PES headers. A PUSI
	// alone could introduce a continuation of the previous picture.
	if m.previous == nil || len(m.current) < 9 {
		return nil
	}
	offset := 9 + int(m.current[8])
	if len(m.current) < offset+6 {
		return nil
	}
	prev := m.previous
	m.previous = nil
	if !videoHeader(m.current) || !startsAUD(m.current[offset:]) {
		return nil
	}
	return s.queuePES(prev)
}

func videoHeader(b []byte) bool {
	return len(b) >= 9 && b[0] == 0 && b[1] == 0 && b[2] == 1 && b[3]&0xf0 == 0xe0 && b[6]&0xf0 == 0x80
}

func startsAUD(b []byte) bool {
	return len(b) >= 5 && bytes.HasPrefix(b, []byte{0, 0, 1, 9}) && b[4]&31 == 16 ||
		len(b) >= 6 && bytes.HasPrefix(b, []byte{0, 0, 0, 1, 9}) && b[5]&31 == 16
}

func pesField(b []byte, prefix byte) (int64, bool) {
	if len(b) < 5 || b[0]&0xf1 != prefix|1 || b[2]&1 == 0 || b[4]&1 == 0 {
		return 0, false
	}
	return tsio.TsToTicks(pio.U40BE(b)), true
}

func (s *Stream) queuePES(b []byte) error {
	if !videoHeader(b) {
		return nil
	}
	if n := int(pio.U16BE(b[4:])); n != 0 && n+6 != len(b) {
		return nil
	}
	h := 9 + int(b[8])
	if h > len(b) || !startsAUD(b[h:]) {
		return nil
	}
	stamp := pesStamp{pid: s.pes.pid, flags: b[7] >> 6, reset: s.pes.reset}
	if stamp.flags < 2 {
		return nil
	}
	var ok bool
	if stamp.pts, ok = pesField(b[9:h], stamp.flags<<4); !ok {
		return nil
	}
	if stamp.flags == 3 {
		if stamp.dts, ok = pesField(b[14:h], 0x10); !ok {
			return nil
		}
	}
	nalus, typ := h264parser.SplitNALUs(b[h:])
	if typ != h264parser.NALU_ANNEXB || !singlePicture(nalus) {
		return nil
	}
	for _, n := range nalus[1:] {
		if n[0]&31 == 6 {
			continue
		}
		if err := s.handleH264Payload(0, n); err != nil {
			s.au, s.auKey = nil, false
			return err
		}
	}
	s.flushTimedAU(&stamp)
	s.pes.reset = false
	return nil
}

// Restrict the input to ordinary ordered slices. In unsigned Exp-Golomb,
// first_mb_in_slice == 0 is exactly a leading one. Reject a second first
// slice even when its AUD is missing. Validate before mutating codec state.
func singlePicture(nalus [][]byte) bool {
	if len(nalus) < 2 || len(nalus[0]) != 2 || nalus[0][0] != 9 || nalus[0][1]&31 != 16 {
		return false
	}
	var vcl byte
	for _, n := range nalus[1:] {
		if len(n) < 2 || n[0]&0x80 != 0 {
			return false
		}
		kind := n[0] & 31
		switch kind {
		case 6, 7, 8:
			if vcl != 0 {
				return false
			}
		case 1, 5:
			if (vcl == 0) != (n[1]&0x80 != 0) || vcl != 0 && kind != vcl {
				return false
			}
			if _, err := h264parser.ParseSliceHeaderFromNALU(n); err != nil {
				return false
			}
			vcl = kind
		default:
			return false
		}
	}
	return vcl != 0
}
