package ts

import (
	"bytes"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

// The demuxer must see the tracks in the order the muxer was given them.
func TestTrackOrder(t *testing.T) {
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	pps := []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	vcd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	acd, err := aacparser.NewCodecDataFromMPEG4AudioConfigBytes([]byte{0x11, 0x90})
	if err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]av.CodecData{{vcd, acd}, {acd, vcd}} {
		for i := 0; i < 20; i++ {
			var buf bytes.Buffer
			m := NewMuxer(&buf)
			if err := m.WriteHeader(order); err != nil {
				t.Fatal(err)
			}
			// The demuxer reads up to the first packet of every track.
			for idx, c := range order {
				data := make([]byte, 20)
				if c.Type() == av.H264 {
					data = []byte{0, 0, 0, 3, 0x65, 0x88, 0x84}
				}
				for k := 0; k < 2; k++ {
					if err := m.WritePacket(av.Packet{Idx: int8(idx), IsKeyFrame: true, Data: data, Time: time.Duration(k) * 40 * time.Millisecond}); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := NewDemuxer(&buf).Streams()
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].Type() != order[0].Type() || got[1].Type() != order[1].Type() {
				t.Fatalf("muxed %v %v, demuxed %v", order[0].Type(), order[1].Type(), got)
			}
		}
	}
}
