package mp4

import (
	"bytes"
	"testing"

	"github.com/deepch/vdk/format/mp4/mp4io"
)

// TestSamplesFromTableUniform fails if a constant stsz size is not applied
// to every sample, or if chunk offsets from a co64 table are narrowed.
func TestSamplesFromTableUniform(t *testing.T) {
	t.Parallel()

	co64 := mp4io.ChunkOffset64{Entries: []uint64{1000, 0x100000000}}
	raw := make([]byte, co64.Len())
	if n := co64.Marshal(raw); n != len(raw) {
		t.Fatalf("Marshal wrote %d bytes, Len %d", n, len(raw))
	}
	var table mp4io.ChunkOffset64
	if _, err := table.Unmarshal(raw, 0); err != nil {
		t.Fatalf("Unmarshal co64: %v", err)
	}
	offsets := make([]int64, len(table.Entries))
	for i, off := range table.Entries {
		offsets[i] = int64(off)
	}

	stsc := &mp4io.SampleToChunk{Entries: []mp4io.SampleToChunkEntry{
		{FirstChunk: 1, SamplesPerChunk: 2, SampleDescId: 1},
		{FirstChunk: 2, SamplesPerChunk: 1, SampleDescId: 1},
	}}
	stsz := &mp4io.SampleSize{SampleSize: 100}
	got, err := SamplesFromTable(stsc, stsz, offsets)
	if err != nil {
		t.Fatalf("SamplesFromTable: %v", err)
	}
	want := []Sample{
		{Offset: 1000, Size: 100},
		{Offset: 1100, Size: 100},
		{Offset: 0x100000000, Size: 100},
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

// TestSamplesFromTablePerSampleSize fails if a zero stsz sample size
// ignores the per-sample entries.
func TestSamplesFromTablePerSampleSize(t *testing.T) {
	t.Parallel()

	stsc := &mp4io.SampleToChunk{Entries: []mp4io.SampleToChunkEntry{
		{FirstChunk: 1, SamplesPerChunk: 2, SampleDescId: 1},
	}}
	stsz := &mp4io.SampleSize{Entries: []uint32{10, 25}}
	got, err := SamplesFromTable(stsc, stsz, []int64{8})
	if err != nil {
		t.Fatalf("SamplesFromTable: %v", err)
	}
	want := []Sample{{Offset: 8, Size: 10}, {Offset: 18, Size: 25}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("samples = %+v, want %+v", got, want)
	}
}

// TestReadClippedCutByFileEnd fails if a sample that runs past the end of
// mdat is not clipped, or if that short sample is not reported.
func TestReadClippedCutByFileEnd(t *testing.T) {
	t.Parallel()

	// The file ends inside the sample. mdat ends at the same offset.
	file := []byte("abcdefghijklmnopqrstuvwxyz")
	mdatEnd := int64(len(file))
	sample := Sample{Offset: 20, Size: 10}
	data, short, err := ReadClipped(bytes.NewReader(file), sample, mdatEnd)
	if err != nil {
		t.Fatalf("ReadClipped: %v", err)
	}
	if !short {
		t.Fatal("sample was not reported short")
	}
	if string(data) != "uvwxyz" {
		t.Fatalf("data = %q, want %q", data, "uvwxyz")
	}

	// Bytes after mdat stay out of the sample even when the reader has them.
	longer := append(append([]byte{}, file...), "0123"...)
	data, short, err = ReadClipped(bytes.NewReader(longer), sample, mdatEnd)
	if err != nil {
		t.Fatalf("ReadClipped past mdat: %v", err)
	}
	if !short || string(data) != "uvwxyz" {
		t.Fatalf("clipped short=%v data=%q", short, data)
	}

	whole := Sample{Offset: 0, Size: 4}
	data, short, err = ReadClipped(bytes.NewReader(file), whole, mdatEnd)
	if err != nil {
		t.Fatalf("ReadClipped full: %v", err)
	}
	if short || string(data) != "abcd" {
		t.Fatalf("full sample short=%v data=%q", short, data)
	}
}
