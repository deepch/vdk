package h264parser

import (
	"bytes"
	"testing"
)

// bitWriter packs exp-Golomb codes MSB first.
type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) bit(v uint) {
	if w.n%8 == 0 {
		w.b = append(w.b, 0)
	}
	if v != 0 {
		w.b[len(w.b)-1] |= 0x80 >> (w.n % 8)
	}
	w.n++
}

func (w *bitWriter) ue(v uint) {
	v++
	n := 0
	for x := v; x > 1; x >>= 1 {
		n++
	}
	for i := 0; i < n; i++ {
		w.bit(0)
	}
	for i := n; i >= 0; i-- {
		w.bit(v >> i & 1)
	}
}

// escape inserts emulation prevention bytes as an encoder does.
func escape(rbsp []byte) []byte {
	var out []byte
	zeros := 0
	for _, b := range rbsp {
		if zeros >= 2 && b <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func TestRemoveEmulationBytes(t *testing.T) {
	for _, c := range []struct{ in, want []byte }{
		{[]byte{0x65, 0x88, 0x84}, []byte{0x65, 0x88, 0x84}},
		{[]byte{0x00, 0x00, 0x03, 0x01}, []byte{0x00, 0x00, 0x01}},
		{[]byte{0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00}, []byte{0x00, 0x00, 0x00, 0x00, 0x00}},
		{[]byte{0x00, 0x00, 0x03}, []byte{0x00, 0x00}}, // cabac_zero_word at the end
	} {
		if got := RemoveH264orH265EmulationBytes(c.in); !bytes.Equal(got, c.want) {
			t.Errorf("% x: % x, want % x", c.in, got, c.want)
		}
	}
	rbsp := []byte{0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x02, 0x00, 0x00, 0x03, 0xff}
	if got := RemoveH264orH265EmulationBytes(escape(rbsp)); !bytes.Equal(got, rbsp) {
		t.Errorf("round trip: % x, want % x", got, rbsp)
	}
}

// A NAL unit as SplitNALUs gives it still has its emulation prevention
// bytes; the slice header must be read from the RBSP. first_mb_in_slice
// 2^23-1 is 23 zero bits, so the encoder escapes the second zero byte.
func TestParseSliceHeaderEmulationBytes(t *testing.T) {
	for _, c := range []struct {
		firstMB, sliceType uint
		want               SliceType
	}{
		{0, 7, SLICE_I},
		{0, 5, SLICE_P},
		{1<<23 - 1, 7, SLICE_I},
		{1<<23 - 1, 1, SLICE_B},
		{1<<24 - 2, 0, SLICE_P},
	} {
		w := &bitWriter{b: []byte{0x65}, n: 8}
		w.ue(c.firstMB)
		w.ue(c.sliceType)
		w.ue(0) // pic_parameter_set_id
		w.bit(1)
		nalu := escape(w.b)
		got, err := ParseSliceHeaderFromNALU(nalu)
		if err != nil || got != c.want {
			t.Errorf("first_mb_in_slice %d slice_type %d (% x): %v %v, want %v", c.firstMB, c.sliceType, nalu, got, err, c.want)
		}
		// The same bytes without escaping (RBSP) parse the same.
		if got, err := ParseSliceHeaderFromNALU(w.b); err != nil || got != c.want {
			t.Errorf("rbsp % x: %v %v, want %v", w.b, got, err, c.want)
		}
	}
	if _, err := ParseSliceHeaderFromNALU([]byte{0x67, 0x42}); err == nil {
		t.Error("SPS parsed as a slice")
	}
	if _, err := ParseSliceHeaderFromNALU([]byte{0x65}); err == nil {
		t.Error("one byte parsed")
	}
}
