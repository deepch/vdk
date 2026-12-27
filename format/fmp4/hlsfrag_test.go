package fmp4

import (
	"bytes"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
)

// Two real parameter sets. A codec-data change has to produce a different
// init, and the init MovieHeader already returned has to keep its bytes.
var (
	setCodecSPS  = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	setCodecPPS  = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	setCodecSPS2 = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0c, 0x83, 0xc6, 0x0c, 0xa8}
	setCodecPPS2 = []byte{0x68, 0xce, 0x3c, 0x80}
)

func h264Codec(t *testing.T, sps, pps []byte) h264parser.CodecData {
	t.Helper()
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

// TestMovieFragmenter_SetCodecData checks that another SPS/PPS rebuilds the
// init, and that the slice MovieHeader returned earlier still equals that
// original init.
func TestMovieFragmenter_SetCodecData(t *testing.T) {
	first := h264Codec(t, setCodecSPS, setCodecPPS)
	second := h264Codec(t, setCodecSPS2, setCodecPPS2)
	f, err := NewMovie([]av.CodecData{first})
	if err != nil {
		t.Fatal(err)
	}
	_, _, before := f.MovieHeader()
	original := append([]byte(nil), before...)

	if err := f.SetCodecData([]av.CodecData{nil}); err == nil {
		t.Fatal("accepted nil codec")
	}
	if _, _, header := f.MovieHeader(); !bytes.Equal(header, original) {
		t.Fatal("failed update changed init")
	}
	f.seqNum = 17
	if err := f.SetCodecData([]av.CodecData{second}); err != nil {
		t.Fatal(err)
	}
	if f.seqNum != 17 {
		t.Fatal("sequence reset")
	}
	_, _, after := f.MovieHeader()
	if bytes.Equal(after, original) {
		t.Fatal("MovieHeader returned the init from before SetCodecData")
	}
	if !bytes.Equal(before, original) {
		t.Fatal("SetCodecData rewrote the init slice MovieHeader already returned")
	}
	if !bytes.Contains(before, setCodecSPS) || bytes.Contains(before, setCodecSPS2) {
		t.Fatal("previous init slice does not still hold the original SPS")
	}
	if !bytes.Contains(after, setCodecSPS2) || !bytes.Contains(after, setCodecPPS2) {
		t.Fatal("new init does not hold the SPS/PPS passed to SetCodecData")
	}
}
