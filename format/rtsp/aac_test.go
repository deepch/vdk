package rtsp

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

func TestAACAccessUnits(t *testing.T) {
	s := &Stream{Sdp: sdp.Media{Type: av.AAC, TimeScale: 48000, SizeLength: 13, IndexLength: 3}}
	c := Client{streams: []*Stream{s}, setupMap: []int{0}}
	const start uint32 = 0xfffffe00
	send := func(ts uint32, payload ...byte) {
		packet := make([]byte, 12)
		packet[0], packet[1] = 0x80, 97
		binary.BigEndian.PutUint32(packet[4:], ts)
		packet = append(packet, payload...)
		if err := s.handleRtpPacket(packet); err != nil {
			t.Fatal(err)
		}
		for i := range packet {
			packet[i] = 0
		}
	}
	send(start, 0, 32, 0, 16, 0, 16, 1, 2, 3, 4)
	s.Sdp.SizeLength, s.Sdp.IndexLength = 0, 0
	send(1536, 0, 16, 0, 8, 5)
	for i, want := range [][]byte{{1, 2}, {3, 4}, {5}} {
		pkt, ok := c.popPacket(0)
		if !ok || !bytes.Equal(pkt.Data, want) || pkt.Time != time.Duration(i)*1024*time.Second/48000 {
			t.Fatalf("AU %d: got %x at %v, ok=%v", i, pkt.Data, pkt.Time, ok)
		}
	}
	if len(s.out) != 0 {
		t.Fatal("extra AU")
	}
}

func TestAACInvalidPayload(t *testing.T) {
	for _, p := range [][]byte{nil, {0}, {0, 0}, {0, 15, 0, 8, 1}, {0, 32, 0, 8}, {0, 16, 0, 0}, {0, 32, 0, 8, 0, 16, 1, 2}, {0, 16, 0, 8, 1, 2}} {
		s := &Stream{Sdp: sdp.Media{Type: av.AAC}, out: []frame{{ts: 7}}}
		if err := s.handleRtpPacket(append(make([]byte, 12), p...)); err == nil || len(s.out) != 1 || s.out[0].ts != 7 {
			t.Errorf("%x: err=%v queue=%v", p, err, s.out)
		}
	}
}

func TestAACIndexDeltaAndPadding(t *testing.T) {
	s := &Stream{Sdp: sdp.Media{Type: av.AAC}}
	packet := []byte{0xa0, 97, 0, 1, 0, 0, 0, 10, 0, 0, 0, 1, 0, 32, 0, 13, 0, 9, 1, 2, 0, 2}
	if err := s.handleRtpPacket(packet); err != nil {
		t.Fatal(err)
	}
	if len(s.out) != 2 || s.out[0].ts != 10 || s.out[1].ts != 2058 {
		t.Fatalf("frames: %v", s.out)
	}
	s.Sdp.SizeLength = 6
	if err := s.handleRtpPacket(packet); err == nil {
		t.Fatal("accepted unsupported layout")
	}
}
