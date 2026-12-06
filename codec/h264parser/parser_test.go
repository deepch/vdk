package h264parser

import (
	"encoding/hex"
	"testing"
)

func TestSplitNALUs(t *testing.T) {
	annexbFrame, _ := hex.DecodeString("00000001223322330000000122332233223300000133000001000001")
	if nalus, typ := SplitNALUs(annexbFrame); typ != NALU_ANNEXB || len(nalus) != 3 {
		t.Errorf("Annex B: type %d, %d NAL units %x", typ, len(nalus), nalus)
	}
	avccFrame, _ := hex.DecodeString("00000008aabbccaabbccaabb00000001aa")
	if nalus, typ := SplitNALUs(avccFrame); typ != NALU_AVCC || len(nalus) != 2 {
		t.Errorf("AVCC: type %d, %d NAL units %x", typ, len(nalus), nalus)
	}
}
