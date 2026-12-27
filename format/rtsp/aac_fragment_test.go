package rtsp

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

func aacFragment(s *Stream, seq uint16, ts, ssrc uint32, marker bool, header uint16, data string) error {
	p := make([]byte, 16)
	p[0], p[1], p[13] = 0x80, 97, 16
	if marker {
		p[1] |= 0x80
	}
	binary.BigEndian.PutUint16(p[2:], seq)
	binary.BigEndian.PutUint32(p[4:], ts)
	binary.BigEndian.PutUint32(p[8:], ssrc)
	binary.BigEndian.PutUint16(p[14:], header)
	p = append(p, data...)
	err := s.handleRtpPacket(p)
	clear(p)
	return err
}

func TestAACFragments(t *testing.T) {
	a, b := &Stream{}, &Stream{}
	for _, s := range []*Stream{a, b} {
		s.Sdp = sdp.Media{Type: av.AAC, PayloadType: 97, TimeScale: 48000}
		s.aacDuration = 1024 * time.Second / 48000
	}
	c := Client{streams: []*Stream{a}, setupMap: []int{0}}
	const start = 0xfffffe00
	const h = 4<<3 | 2
	for _, err := range []error{
		aacFragment(a, 65534, start, 7, false, h, "a"),
		aacFragment(b, 65534, start, 7, false, h, "x"),
		aacFragment(a, 65535, start, 7, false, h, "bc"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(a.out)+len(b.out) != 0 {
		t.Fatal("partial output")
	}
	for _, err := range []error{
		aacFragment(b, 65535, start, 7, true, h, "yzw"),
		aacFragment(a, 0, start, 7, true, h, "d"),
		aacFragment(a, 1, 512, 7, false, 8, "e"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(b.out) != 1 || string(b.out[0].data) != "xyzw" {
		t.Fatal(b.out)
	}
	for i, want := range []string{"abcd", "e"} {
		p, ok := c.popPacket(0)
		if !ok || p.Duration != 1024*time.Second/48000 || string(p.Data) != want || p.Time != time.Duration(i)*1024*time.Second/48000 {
			t.Fatalf("got %+v, want %s", p, want)
		}
	}
}

func TestAACFragmentReset(t *testing.T) {
	for _, tc := range []struct {
		name     string
		seq      uint16
		ts, ssrc uint32
		marker   bool
		header   uint16
		data     string
	}{
		{"loss", 3, 10, 7, true, 32, "cd"}, {"duplicate", 1, 10, 7, true, 32, "ab"},
		{"timestamp", 2, 11, 7, true, 32, "cd"}, {"source", 2, 10, 8, true, 32, "cd"},
		{"index", 2, 10, 7, true, 33, "cd"}, {"size", 2, 10, 7, true, 40, "cde"},
		{"early marker", 2, 10, 7, true, 32, "c"}, {"missing marker", 2, 10, 7, false, 32, "cd"},
		{"overflow", 2, 10, 7, true, 32, "cde"}, {"empty", 2, 10, 7, false, 32, ""},
		{"invalid", 2, 10, 7, false, 0, "c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Stream{Sdp: sdp.Media{Type: av.AAC}}
			if err := aacFragment(s, 1, 10, 7, false, 32, "ab"); err != nil {
				t.Fatal(err)
			}
			aacFragment(s, tc.seq, tc.ts, tc.ssrc, tc.marker, tc.header, tc.data)
			aacFragment(s, 2, 10, 7, true, 32, "cd")
			if len(s.out) != 0 {
				t.Fatal("corrupt AU", s.out)
			}
			if err := aacFragment(s, 3, 20, 7, false, 16, "x"); err != nil {
				t.Fatal(err)
			}
			if err := aacFragment(s, 4, 20, 7, true, 16, "y"); err != nil {
				t.Fatal(err)
			}
			if len(s.out) != 1 || string(s.out[0].data) != "xy" {
				t.Fatal(s.out)
			}
		})
	}
}

func TestAACFragmentReplacement(t *testing.T) {
	s := &Stream{Sdp: sdp.Media{Type: av.AAC}}
	for _, err := range []error{
		aacFragment(s, 1, 1, 1, false, 16, "a"),
		aacFragment(s, 2, 2, 1, false, 16, "b"),
		aacFragment(s, 3, 2, 2, false, 16, "c"),
		aacFragment(s, 4, 2, 2, true, 16, "d"),
		aacFragment(s, 5, 3, 2, false, 16, "e"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.handleRtpPacket(make([]byte, 11)); err == nil {
		t.Fatal("accepted short RTP header")
	}
	if err := aacFragment(s, 6, 3, 2, true, 16, "f"); err != nil {
		t.Fatal(err)
	}
	if len(s.out) != 1 || string(s.out[0].data) != "cd" || s.out[0].ts != 2 {
		t.Fatal(s.out)
	}
}
