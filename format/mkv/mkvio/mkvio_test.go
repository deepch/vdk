package mkvio

import (
	"bytes"
	"io"
	"testing"
)

func TestSizes(t *testing.T) {
	for _, size := range []int64{0, 1, 126, 127, 128, 16382, 16383, 1 << 20, 1<<56 - 2} {
		b := AppendHeader(nil, Cluster, size)
		r := NewReader(bytes.NewReader(append(b, make([]byte, 8)...)))
		h, err := r.ReadHeader()
		if err != nil || h.ID != Cluster || h.Size != size || h.DataPos != int64(len(b)) {
			t.Errorf("size %d: %+v %v", size, h, err)
		}
	}
	r := NewReader(bytes.NewReader(AppendUnknownSize(AppendID(nil, Segment))))
	if h, err := r.ReadHeader(); err != nil || h.Size != UnknownSize || h.End() != -1 {
		t.Errorf("unknown size: %+v %v", h, err)
	}
	for _, v := range []uint64{0, 1, 255, 256, 1 << 40} {
		els, err := Children(AppendUint(nil, TrackUID, v))
		if err != nil || len(els) != 1 {
			t.Fatal(err)
		}
		if got, _ := Uint(els[0].Data); got != v {
			t.Errorf("uint %d: %d", v, got)
		}
	}
	for n := 2; n < 300; n++ {
		b := AppendVoid(nil, n)
		els, err := Children(b)
		if len(b) != n || err != nil || len(els) != 1 || els[0].ID != Void {
			t.Fatalf("void %d: %d bytes %v", n, len(b), err)
		}
	}
}

func TestReaderErrors(t *testing.T) {
	r := NewReader(bytes.NewReader(nil))
	if _, err := r.ReadHeader(); err != io.EOF {
		t.Errorf("empty: %v", err)
	}
	r = NewReader(bytes.NewReader([]byte{0x1A, 0x45}))
	if _, err := r.ReadHeader(); err != io.ErrUnexpectedEOF {
		t.Errorf("truncated: %v", err)
	}
	r = NewReader(bytes.NewReader([]byte{0x00, 0x81}))
	if _, err := r.ReadHeader(); err == nil {
		t.Error("zero ID byte accepted")
	}
	r = NewReader(bytes.NewReader([]byte{0x81, 0x85, 1}))
	h, _ := r.ReadHeader()
	if _, err := r.ReadData(h, 100); err != io.ErrUnexpectedEOF {
		t.Errorf("short data: %v", err)
	}
	if _, err := Children([]byte{0x81, 0x85, 1}); err == nil {
		t.Error("child overrunning its parent accepted")
	}
}

func TestBlocks(t *testing.T) {
	b := AppendSimpleBlock(nil, 2, -5, true, []byte("frame"))
	els, _ := Children(b)
	blk, err := ParseBlock(els[0].Data)
	if err != nil || blk.Track != 2 || blk.Timestamp != -5 || !blk.Keyframe() || len(blk.Frames) != 1 || string(blk.Frames[0]) != "frame" {
		t.Fatalf("%+v %v", blk, err)
	}

	frames := []string{string(make([]byte, 300)), "ab", "cdef"}
	head := []byte{0x81, 0x00, 0x10}
	xiph := append(append([]byte(nil), head...), 0x02, 2, 0xFF, 45, 2)
	// EBML lace: first size 300 (2-byte vint 0x412C), second as signed
	// difference 2-300 = -298 (2-byte vint, bias 8191)
	diff := uint64(-298 + 8191)
	ebml := append(append([]byte(nil), head...), 0x06, 2, 0x41, 0x2C, byte(0x40|diff>>8), byte(diff))
	fixed := append(append([]byte(nil), head...), 0x04, 2)
	for i, tc := range []struct {
		data   []byte
		frames []string
	}{
		{xiph, frames},
		{ebml, frames},
		{fixed, []string{"abc", "def", "ghi"}},
	} {
		data := tc.data
		if i == 2 {
			data = append(data, "abcdefghi"...)
		} else {
			for _, f := range tc.frames {
				data = append(data, f...)
			}
		}
		blk, err := ParseBlock(data)
		if err != nil || len(blk.Frames) != len(tc.frames) {
			t.Fatalf("lacing %d: %v %d frames", i, err, len(blk.Frames))
		}
		for j, f := range blk.Frames {
			if string(f) != tc.frames[j] {
				t.Errorf("lacing %d frame %d: %d bytes, want %d", i, j, len(f), len(tc.frames[j]))
			}
		}
	}
	for _, bad := range [][]byte{nil, {0x81}, {0x81, 0, 0, 0x02}, {0x81, 0, 0, 0x02, 1, 0xFF}, {0x81, 0, 0, 0x04, 1, 1, 2, 3}} {
		if _, err := ParseBlock(bad); err == nil {
			t.Errorf("% x accepted", bad)
		}
	}
}
