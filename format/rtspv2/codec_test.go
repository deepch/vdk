package rtspv2

import (
	"encoding/hex"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

// Parameter sets of a 1280x720 libx265 clip.
var (
	hevcVPS, _ = hex.DecodeString("40010c01ffff01600000030090000003000003005dba0240")
	hevcSPS, _ = hex.DecodeString("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	hevcPPS, _ = hex.DecodeString("4401c172b44240")
)

// TestAddVideoCodecWait: without usable parameter sets in the SDP the
// video gets empty codec data at its own index and WaitCodec is set, for
// H.265 as for H.264, and the parameter sets from the stream replace it
// (issue #106: the empty H.264 codec data became "avc1.000000").
func TestAddVideoCodecWait(t *testing.T) {
	for _, tc := range []struct {
		name  string
		media sdp.Media
		typ   av.CodecType
	}{
		{"H.264 without sprop", sdp.Media{Type: av.H264}, av.H264},
		{"H.264 broken sprop", sdp.Media{Type: av.H264, SpropParameterSets: [][]byte{{0x67}, {0x68}}}, av.H264},
		{"H.265 without sprop", sdp.Media{Type: av.H265}, av.H265},
		{"H.265 broken sprop", sdp.Media{Type: av.H265, SpropVPS: []byte{0x40, 1}, SpropSPS: []byte{0x42, 1}, SpropPPS: []byte{0x44, 1}}, av.H265},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &RTSPClient{Signals: make(chan int, 10)}
			c.addVideoCodec(tc.media)
			if !c.WaitCodec || len(c.CodecData) != 1 || c.CodecData[0].Type() != tc.typ {
				t.Fatalf("WaitCodec %v, codec data %v", c.WaitCodec, c.CodecData)
			}
			if tc.typ == av.H265 {
				c.CodecUpdateVPS(hevcVPS)
				c.CodecUpdateSPS(hevcSPS)
				c.CodecUpdatePPS(hevcPPS)
				if cd, ok := c.CodecData[0].(h265parser.CodecData); !ok || cd.Width() != 1280 {
					t.Fatalf("after update: %#v", c.CodecData[0])
				}
				return
			}
			sps, _ := hex.DecodeString("6764001fac2b402802dd80880000030008000003019478c1955000")
			c.CodecUpdateSPS(sps)
			c.CodecUpdatePPS([]byte{0x68, 0xee, 0x3c, 0xb0})
			if cd, ok := c.CodecData[0].(h264parser.CodecData); !ok || cd.Tag() != "avc1.64001F" {
				t.Fatalf("after update: %#v", c.CodecData[0])
			}
			if len(c.Signals) == 0 {
				t.Fatal("no SignalCodecUpdate")
			}
		})
	}
}
