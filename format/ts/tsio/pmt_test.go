package tsio

import "testing"

// A descriptor that ends exactly at the end of the ES info, as the ISO 639
// language descriptor ffmpeg writes for audio, must parse.
func TestParseDescsLastDescriptor(t *testing.T) {
	descs, err := PMT{}.parseDescs([]byte{0x0a, 4, 'e', 'n', 'g', 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(descs) != 1 || descs[0].Tag != 0x0a || string(descs[0].Data[:3]) != "eng" {
		t.Fatalf("descs %+v", descs)
	}
	if _, err := (PMT{}).parseDescs([]byte{0x0a, 5, 'e', 'n', 'g', 0}); err == nil {
		t.Fatal("truncated descriptor parsed")
	}
}
