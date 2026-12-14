package mp4

import (
	"errors"
	"io"
	"testing"

	"github.com/deepch/vdk/format/mp4/mp4io"
	"github.com/deepch/vdk/utils/bits/pio"
)

func be32(v uint32) []byte {
	var b [4]byte
	pio.PutU32BE(b[:], v)
	return b[:]
}

func be64(v uint64) []byte {
	var b [8]byte
	pio.PutU64BE(b[:], v)
	return b[:]
}

func box(tag string, body []byte) []byte {
	b := make([]byte, 8+len(body))
	pio.PutU32BE(b, uint32(len(b)))
	copy(b[4:], tag)
	copy(b[8:], body)
	return b
}

func fullBox(tag string, version byte, flags uint32, payload []byte) []byte {
	body := make([]byte, 4+len(payload))
	body[0] = version
	body[1] = byte(flags >> 16)
	body[2] = byte(flags >> 8)
	body[3] = byte(flags)
	copy(body[4:], payload)
	return box(tag, body)
}

func moofBox(children ...[]byte) []byte {
	var body []byte
	for _, c := range children {
		body = append(body, c...)
	}
	return box("moof", body)
}

func trafBox(children ...[]byte) []byte {
	var body []byte
	for _, c := range children {
		body = append(body, c...)
	}
	return box("traf", body)
}

func tfhdBox(flags, trackID uint32, fields ...[]byte) []byte {
	payload := be32(trackID)
	for _, f := range fields {
		payload = append(payload, f...)
	}
	return fullBox("tfhd", 0, flags, payload)
}

func tfdtBox(version byte, t uint64) []byte {
	var payload []byte
	if version > 0 {
		payload = be64(t)
	} else {
		payload = be32(uint32(t))
	}
	return fullBox("tfdt", version, 0, payload)
}

func trunBox(version byte, flags, count uint32, rest []byte) []byte {
	payload := append(be32(count), rest...)
	return fullBox("trun", version, flags, payload)
}

func wantSamples(t *testing.T, got []SampleRef, err error, want []SampleRef) {
	t.Helper()
	if err != nil {
		t.Fatalf("SamplesFromFrag: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("samples = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestSamplesFromFragTrexDefaults fails if a run that omits duration,
// size, and flags does not take those values from trex.
func TestSamplesFromFragTrexDefaults(t *testing.T) {
	t.Parallel()

	trex := &mp4io.TrackExtend{
		TrackId:               1,
		DefaultSampleDuration: 30,
		DefaultSampleSize:     8,
		DefaultSampleFlags:    0x00010000,
	}
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF, 1),
		trunBox(0, mp4io.TRUN_DATA_OFFSET, 2, be32(50)),
	))
	got, err := SamplesFromFrag(moof, 1000, trex)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 1050, Size: 8, DTS: 0, CTS: 0, Key: false},
		{Offset: 1058, Size: 8, DTS: 30, CTS: 30, Key: false},
	})
}

// TestSamplesFromFragTfhdOverridesTrex fails if a track fragment header
// default loses to trex.
func TestSamplesFromFragTfhdOverridesTrex(t *testing.T) {
	t.Parallel()

	trex := &mp4io.TrackExtend{
		DefaultSampleDuration: 99,
		DefaultSampleSize:     99,
		DefaultSampleFlags:    0x00010000,
	}
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF|
			mp4io.TFHD_DEFAULT_DURATION|
			mp4io.TFHD_DEFAULT_SIZE|
			mp4io.TFHD_DEFAULT_FLAGS, 1,
			be32(11), be32(3), be32(0x02000000)),
		trunBox(0, mp4io.TRUN_DATA_OFFSET, 1, be32(8)),
	))
	got, err := SamplesFromFrag(moof, 0, trex)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 8, Size: 3, DTS: 0, CTS: 0, Key: true},
	})
}

// TestSamplesFromFragBoxFlagsOnEverySample fails if the first sample
// flags are treated as the field mask. Those flags are the first
// sample's sample flags. The box flags say every sample has a duration
// and a size.
func TestSamplesFromFragBoxFlagsOnEverySample(t *testing.T) {
	t.Parallel()

	const moofOffset = 5000
	rest := be32(100)                        // data offset
	rest = append(rest, be32(0x02000000)...) // first sample flags: sync
	rest = append(rest, be32(10)...)         // sample 0 duration
	rest = append(rest, be32(4)...)          // sample 0 size
	rest = append(rest, be32(20)...)         // sample 1 duration
	rest = append(rest, be32(6)...)          // sample 1 size
	var flags uint32 = mp4io.TRUN_DATA_OFFSET | mp4io.TRUN_FIRST_SAMPLE_FLAGS |
		mp4io.TRUN_SAMPLE_DURATION | mp4io.TRUN_SAMPLE_SIZE
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF|mp4io.TFHD_DEFAULT_FLAGS, 1, be32(0x00010000)),
		tfdtBox(0, 1000),
		trunBox(0, flags, 2, rest),
	))
	got, err := SamplesFromFrag(moof, moofOffset, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 5100, Size: 4, DTS: 1000, CTS: 1000, Key: true},
		{Offset: 5104, Size: 6, DTS: 1010, CTS: 1010, Key: false},
	})
}

// TestSamplesFromFragSignedCompositionTime fails if a version 1
// composition offset is read as an unsigned value.
func TestSamplesFromFragSignedCompositionTime(t *testing.T) {
	t.Parallel()

	var flags uint32 = mp4io.TRUN_DATA_OFFSET | mp4io.TRUN_SAMPLE_DURATION |
		mp4io.TRUN_SAMPLE_SIZE | mp4io.TRUN_SAMPLE_CTS
	rest := append(be32(0), be32(40)...)
	rest = append(rest, be32(2)...)
	rest = append(rest, be32(0xfffffffe)...) // -2
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF, 1),
		tfdtBox(0, 100),
		trunBox(1, flags, 1, rest),
	))
	got, err := SamplesFromFrag(moof, 10, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 10, Size: 2, DTS: 100, CTS: 98, Key: true},
	})
}

// TestSamplesFromFragUnsignedCompositionTime fails if a version 0
// composition offset with the high bit set is sign-extended.
func TestSamplesFromFragUnsignedCompositionTime(t *testing.T) {
	t.Parallel()

	var flags uint32 = mp4io.TRUN_SAMPLE_CTS
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF|mp4io.TFHD_DEFAULT_SIZE, 1, be32(1)),
		tfdtBox(0, 5),
		trunBox(0, flags, 1, be32(0xffffffff)),
	))
	got, err := SamplesFromFrag(moof, 0, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 0, Size: 1, DTS: 5, CTS: 5 + 4294967295, Key: true},
	})
}

// TestSamplesFromFragTruncatedTrun fails if a trun that ends inside the
// second sample drops the first sample or returns a nil error.
func TestSamplesFromFragTruncatedTrun(t *testing.T) {
	t.Parallel()

	rest := append(be32(20), be32(9)...) // one size, second size missing
	raw := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF, 1),
		trunBox(0, mp4io.TRUN_DATA_OFFSET|mp4io.TRUN_SAMPLE_SIZE, 2, rest),
	))
	got, err := SamplesFromFrag(raw, 100, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("error = %v, want %v", err, io.ErrUnexpectedEOF)
	}
	want := []SampleRef{{Offset: 120, Size: 9, DTS: 0, CTS: 0, Key: true}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("samples = %+v, want %+v", got, want)
	}
}

// TestSamplesFromFragFirstSampleFlags fails if the first sample flag
// value is applied to later samples, or if a per-sample flags field is
// skipped when the box says it is present.
func TestSamplesFromFragFirstSampleFlags(t *testing.T) {
	t.Parallel()

	rest := be32(4)                          // data offset
	rest = append(rest, be32(0x02000000)...) // first sample flags
	rest = append(rest, be32(4)...)          // sample 0 size
	rest = append(rest, be32(0x00010000)...) // sample 0 flags, ignored
	rest = append(rest, be32(6)...)          // sample 1 size
	rest = append(rest, be32(0x00010000)...) // sample 1 flags: non-sync
	var flags uint32 = mp4io.TRUN_DATA_OFFSET | mp4io.TRUN_FIRST_SAMPLE_FLAGS |
		mp4io.TRUN_SAMPLE_SIZE | mp4io.TRUN_SAMPLE_FLAGS
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF, 1),
		trunBox(0, flags, 2, rest),
	))
	got, err := SamplesFromFrag(moof, 0, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 4, Size: 4, DTS: 0, CTS: 0, Key: true},
		{Offset: 8, Size: 6, DTS: 0, CTS: 0, Key: false},
	})
}

// TestSamplesFromFragBaseDataOffset fails if the data offset is added
// to the moof position instead of the tfhd base, or if that offset is
// read as an unsigned distance.
func TestSamplesFromFragBaseDataOffset(t *testing.T) {
	t.Parallel()

	trex := &mp4io.TrackExtend{DefaultSampleSize: 6, DefaultSampleFlags: 0x00010000}
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_BASE_DATA_OFFSET, 1, be64(10000)),
		trunBox(0, mp4io.TRUN_DATA_OFFSET, 1, be32(0xffffffec)), // -20
	))
	got, err := SamplesFromFrag(moof, 50, trex)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 9980, Size: 6, DTS: 0, CTS: 0, Key: false},
	})
}

// TestSamplesFromFragDecodeTime64 fails if a version 1 decode time
// keeps only the low 32 bits.
func TestSamplesFromFragDecodeTime64(t *testing.T) {
	t.Parallel()

	const base = uint64(1<<32) + 50
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF|mp4io.TFHD_DEFAULT_DURATION|mp4io.TFHD_DEFAULT_SIZE, 1,
			be32(10), be32(2)),
		tfdtBox(1, base),
		trunBox(0, 0, 2, nil),
	))
	got, err := SamplesFromFrag(moof, 7, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 7, Size: 2, DTS: int64(base), CTS: int64(base), Key: true},
		{Offset: 9, Size: 2, DTS: int64(base) + 10, CTS: int64(base) + 10, Key: true},
	})
}

// TestSamplesFromFragNextRunContinues fails if a second trun with no
// data offset restarts at the base instead of after the first run.
func TestSamplesFromFragNextRunContinues(t *testing.T) {
	t.Parallel()

	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF, 1),
		trunBox(0, mp4io.TRUN_DATA_OFFSET|mp4io.TRUN_SAMPLE_SIZE, 1, append(be32(100), be32(10)...)),
		trunBox(0, mp4io.TRUN_SAMPLE_SIZE, 1, be32(4)),
	))
	got, err := SamplesFromFrag(moof, 0, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 100, Size: 10, Key: true},
		{Offset: 110, Size: 4, Key: true},
	})
}

// TestSamplesFromFragImplicitBaseChains fails if a later track fragment
// with no base of its own starts at the moof instead of at the end of
// the previous track's samples.
func TestSamplesFromFragImplicitBaseChains(t *testing.T) {
	t.Parallel()

	moof := moofBox(
		trafBox(
			tfhdBox(0, 1),
			trunBox(0, mp4io.TRUN_SAMPLE_SIZE, 1, be32(15)),
		),
		trafBox(
			tfhdBox(0, 2),
			trunBox(0, mp4io.TRUN_SAMPLE_SIZE, 1, be32(5)),
		),
	)
	got, err := SamplesFromFrag(moof, 400, nil)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 400, Size: 15, Key: true},
		{Offset: 415, Size: 5, Key: true},
	})
}

// TestSamplesFromFragEmptyDuration fails if duration-is-empty still
// takes a duration from trex.
func TestSamplesFromFragEmptyDuration(t *testing.T) {
	t.Parallel()

	trex := &mp4io.TrackExtend{DefaultSampleDuration: 50, DefaultSampleSize: 1}
	moof := moofBox(trafBox(
		tfhdBox(mp4io.TFHD_DEFAULT_BASE_IS_MOOF|mp4io.TFHD_DURATION_IS_EMPTY, 1),
		trunBox(0, 0, 2, nil),
	))
	got, err := SamplesFromFrag(moof, 3, trex)
	wantSamples(t, got, err, []SampleRef{
		{Offset: 3, Size: 1, DTS: 0, CTS: 0, Key: true},
		{Offset: 4, Size: 1, DTS: 0, CTS: 0, Key: true},
	})
}

// TestSamplesFromFragNotAMoof fails if a box that is not a moof is read
// as a fragment.
func TestSamplesFromFragNotAMoof(t *testing.T) {
	t.Parallel()

	_, err := SamplesFromFrag(box("mdat", []byte{1, 2, 3, 4}), 0, nil)
	if err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("error = %v, want a fragment error", err)
	}
	_, err = SamplesFromFrag(nil, 0, nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("empty error = %v, want %v", err, io.ErrUnexpectedEOF)
	}
}

// TestTrackFragRunUnmarshalPanicsOnShortTrun fails if a short trun no
// longer panics inside TrackFragRun.Unmarshal.
func TestTrackFragRunUnmarshalPanicsOnShortTrun(t *testing.T) {
	t.Parallel()

	// Count is 2 and each later sample needs a size. The buffer ends
	// before any sample bytes. Sample 0 uses the first-sample flags,
	// which are zero, so the panic is on the second sample.
	raw := trunBox(0, mp4io.TRUN_SAMPLE_SIZE, 2, nil)
	defer func() {
		if recover() == nil {
			t.Fatal("short trun did not panic")
		}
	}()
	var run mp4io.TrackFragRun
	_, _ = run.Unmarshal(raw, 0)
}
