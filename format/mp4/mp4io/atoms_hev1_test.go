package mp4io

import (
	"bytes"
	"testing"

	"github.com/deepch/vdk/utils/bits/pio"
)

// TestHEV1InBand fails if the hev1 fourcc is missing or if the existing
// hvc1 constant is renamed or given a different value.
func TestHEV1InBand(t *testing.T) {
	t.Parallel()
	if HEV1 != Tag(0x68766331) {
		t.Fatalf("HEV1 = %#x, want hvc1", uint32(HEV1))
	}
	if HEV1InBand != Tag(0x68657631) {
		t.Fatalf("HEV1InBand = %#x, want hev1", uint32(HEV1InBand))
	}
	if HEV1 == HEV1InBand {
		t.Fatal("HEV1 and HEV1InBand are the same fourcc")
	}
}

// TestHV1DescFormatMarshal fails if a zero Format stops writing today's
// hvc1 bytes, or if an explicit hev1 Format writes any byte other than
// that fourcc differently.
func TestHV1DescFormatMarshal(t *testing.T) {
	t.Parallel()
	zero := HV1Desc{
		Width:  320,
		Height: 240,
		Conf:   &HV1Conf{Data: []byte{0x01, 0x02, 0x03, 0x04}},
	}
	zb := make([]byte, zero.Len())
	if n := zero.Marshal(zb); n != len(zb) {
		t.Fatalf("Marshal wrote %d bytes, buffer is %d", n, len(zb))
	}
	if got := Tag(pio.U32BE(zb[4:])); got != HEV1 {
		t.Fatalf("zero Format fourcc = %s, want hvc1", got)
	}
	if zero.Tag() != HEV1 {
		t.Fatalf("zero Format Tag() = %s, want hvc1", zero.Tag())
	}

	same := zero
	same.Format = HEV1
	sb := make([]byte, same.Len())
	same.Marshal(sb)
	if !bytes.Equal(zb, sb) {
		t.Fatal("Format hvc1 marshaled differently from a zero Format")
	}

	inband := zero
	inband.Format = HEV1InBand
	ib := make([]byte, inband.Len())
	inband.Marshal(ib)
	if got := Tag(pio.U32BE(ib[4:])); got != HEV1InBand {
		t.Fatalf("in-band fourcc = %s, want hev1", got)
	}
	if inband.Tag() != HEV1InBand {
		t.Fatalf("in-band Tag() = %s, want hev1", inband.Tag())
	}
	copy(ib[4:8], zb[4:8])
	if !bytes.Equal(zb, ib) {
		t.Fatal("hev1 marshal changed bytes other than the fourcc")
	}
}

// TestSampleDescUnmarshalHV1 fails if hvc1 or hev1 is left in Unknowns,
// if the fourcc is not stored on HV1Desc, or if writing the entry back
// changes the bytes.
func TestSampleDescUnmarshalHV1(t *testing.T) {
	t.Parallel()
	entry := HV1Desc{
		DataRefIdx: 1,
		Width:      320,
		Height:     240,
		Conf:       &HV1Conf{Data: []byte{0x0a, 0x0b, 0x0c}},
	}
	raw := make([]byte, entry.Len())
	entry.Marshal(raw)

	t.Run("hvc1", func(t *testing.T) {
		stsd := unmarshalSampleDesc(t, raw)
		if stsd.HV1Desc == nil {
			t.Fatal("hvc1 was not stored in HV1Desc")
		}
		if len(stsd.Unknowns) != 0 {
			t.Fatalf("hvc1 left %d unknown atoms", len(stsd.Unknowns))
		}
		if stsd.HV1Desc.Format != HEV1 {
			t.Fatalf("Format = %s, want hvc1", stsd.HV1Desc.Format)
		}
		if stsd.HV1Desc.Width != 320 || stsd.HV1Desc.Height != 240 {
			t.Fatalf("size = %dx%d, want 320x240", stsd.HV1Desc.Width, stsd.HV1Desc.Height)
		}
		if stsd.HV1Desc.Conf == nil || !bytes.Equal(stsd.HV1Desc.Conf.Data, []byte{0x0a, 0x0b, 0x0c}) {
			t.Fatalf("hvcC = %v", stsd.HV1Desc.Conf)
		}
		if got := marshalSampleDescEntry(t, stsd); !bytes.Equal(got, raw) {
			t.Fatal("hvc1 round trip changed the sample entry")
		}
	})

	t.Run("hev1", func(t *testing.T) {
		hev := append([]byte(nil), raw...)
		pio.PutU32BE(hev[4:], uint32(HEV1InBand))
		stsd := unmarshalSampleDesc(t, hev)
		if stsd.HV1Desc == nil {
			t.Fatal("hev1 was not stored in HV1Desc")
		}
		if len(stsd.Unknowns) != 0 {
			t.Fatalf("hev1 left %d unknown atoms", len(stsd.Unknowns))
		}
		if stsd.HV1Desc.Format != HEV1InBand {
			t.Fatalf("Format = %s, want hev1", stsd.HV1Desc.Format)
		}
		if got := marshalSampleDescEntry(t, stsd); !bytes.Equal(got, hev) {
			t.Fatal("hev1 round trip changed the sample entry")
		}
	})
}

func unmarshalSampleDesc(t *testing.T, entry []byte) SampleDesc {
	t.Helper()
	box := make([]byte, 16+len(entry))
	pio.PutU32BE(box[0:], uint32(len(box)))
	pio.PutU32BE(box[4:], uint32(STSD))
	pio.PutU32BE(box[12:], 1)
	copy(box[16:], entry)
	var stsd SampleDesc
	n, err := stsd.Unmarshal(box, 0)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if n != len(box) {
		t.Fatalf("Unmarshal read %d bytes, box is %d", n, len(box))
	}
	return stsd
}

func marshalSampleDescEntry(t *testing.T, stsd SampleDesc) []byte {
	t.Helper()
	if stsd.HV1Desc == nil {
		t.Fatal("no HV1Desc to marshal")
	}
	b := make([]byte, stsd.HV1Desc.Len())
	stsd.HV1Desc.Marshal(b)
	return b
}

// TestTrackGetHV1Conf fails if the hvcC of an hvc1 or hev1 track is not
// returned, or if a track without one reports a configuration.
func TestTrackGetHV1Conf(t *testing.T) {
	t.Parallel()
	conf := &HV1Conf{Data: []byte{0x11, 0x22}}
	for _, format := range []Tag{0, HEV1, HEV1InBand} {
		trak := &Track{
			Media: &Media{
				Info: &MediaInfo{
					Sample: &SampleTable{
						SampleDesc: &SampleDesc{
							HV1Desc: &HV1Desc{Format: format, Conf: conf},
						},
					},
				},
			},
		}
		got := trak.GetHV1Conf()
		if got != conf {
			t.Fatalf("Format %s GetHV1Conf = %v, want the hvcC", format, got)
		}
	}

	empty := &Track{
		Media: &Media{
			Info: &MediaInfo{
				Sample: &SampleTable{
					SampleDesc: &SampleDesc{HV1Desc: &HV1Desc{}},
				},
			},
		},
	}
	if got := empty.GetHV1Conf(); got != nil {
		t.Fatalf("track without hvcC returned %#v", got)
	}
}
