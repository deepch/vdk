package mp4io

import (
	"testing"

	"github.com/deepch/vdk/utils/bits/pio"
)

// TestChunkOffset64RoundTrip fails if a co64 table does not keep offsets
// that do not fit in 32 bits, or if the box type is not co64.
func TestChunkOffset64RoundTrip(t *testing.T) {
	t.Parallel()

	want := ChunkOffset64{
		Version: 0,
		Flags:   0x010203,
		Entries: []uint64{0x100000000, 0x1ffffffff},
	}
	raw := make([]byte, want.Len())
	if n := want.Marshal(raw); n != len(raw) {
		t.Fatalf("Marshal wrote %d bytes, Len %d", n, len(raw))
	}
	if string(raw[4:8]) != "co64" {
		t.Fatalf("type = %q, want co64", raw[4:8])
	}
	if pio.U32BE(raw[0:]) != uint32(len(raw)) {
		t.Fatalf("size = %d, want %d", pio.U32BE(raw[0:]), len(raw))
	}
	if pio.U8(raw[8:]) != 0 || pio.U24BE(raw[9:]) != 0x010203 {
		t.Fatalf("version/flags = %d/%06x", pio.U8(raw[8:]), pio.U24BE(raw[9:]))
	}
	if pio.U32BE(raw[12:]) != 2 {
		t.Fatalf("entry count = %d, want 2", pio.U32BE(raw[12:]))
	}
	if pio.U64BE(raw[16:]) != 0x100000000 || pio.U64BE(raw[24:]) != 0x1ffffffff {
		t.Fatalf("entries = %#x %#x", pio.U64BE(raw[16:]), pio.U64BE(raw[24:]))
	}

	var got ChunkOffset64
	n, err := got.Unmarshal(raw, 40)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if n != len(raw) || got.Tag() != CO64 || got.Version != want.Version || got.Flags != want.Flags {
		t.Fatalf("n=%d tag=%s got=%+v", n, got.Tag(), got)
	}
	if len(got.Entries) != len(want.Entries) || got.Entries[0] != want.Entries[0] || got.Entries[1] != want.Entries[1] {
		t.Fatalf("entries = %#x, want %#x", got.Entries, want.Entries)
	}
	if _, gotSize := got.Pos(); gotSize != len(raw) || got.Offset != 40 {
		t.Fatalf("pos = %d,%d", got.Offset, gotSize)
	}
}

// TestChunkOffset64ShortBuffer fails if a co64 box cut inside an offset
// is accepted.
func TestChunkOffset64ShortBuffer(t *testing.T) {
	t.Parallel()

	full := ChunkOffset64{Entries: []uint64{0x100000000, 0x200000000}}
	raw := make([]byte, full.Len())
	full.Marshal(raw)
	var got ChunkOffset64
	if _, err := got.Unmarshal(raw[:len(raw)-4], 0); err == nil {
		t.Fatal("Unmarshal accepted a short co64 table")
	}
}
