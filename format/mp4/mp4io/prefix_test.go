package mp4io

import (
	"bytes"
	"testing"

	"github.com/deepch/vdk/utils/bits/pio"
)

type boxMarshaler interface {
	Marshal([]byte) int
	Len() int
}

func mustMarshal(t *testing.T, box boxMarshaler) []byte {
	t.Helper()
	raw := make([]byte, box.Len())
	n := box.Marshal(raw)
	if n != len(raw) {
		t.Fatalf("Marshal wrote %d bytes, Len %d", n, len(raw))
	}
	return raw
}

func cutMiddle(raw []byte, entrySize int) []byte {
	return raw[:len(raw)-entrySize/2]
}

// TestUnmarshalPrefixFull fails if a complete table does not match Unmarshal.
func TestUnmarshalPrefixFull(t *testing.T) {
	t.Parallel()

	t.Run("stts", func(t *testing.T) {
		t.Parallel()
		want := TimeToSample{
			Flags: 0xab,
			Entries: []TimeToSampleEntry{
				{Count: 1, Duration: 1000},
				{Count: 2, Duration: 3000},
			},
		}
		raw := mustMarshal(t, want)
		var strict, got TimeToSample
		sn, serr := strict.Unmarshal(raw, 32)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 32)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != 0 || n != sn || !timeToSampleEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d got=%+v, strict n=%d %+v", n, missing, got, sn, strict)
		}
		again := mustMarshal(t, strict)
		if !bytes.Equal(again, raw) {
			t.Fatalf("Marshal bytes changed\n got %x\nwant %x", again, raw)
		}
	})

	t.Run("stsc", func(t *testing.T) {
		t.Parallel()
		want := SampleToChunk{Entries: []SampleToChunkEntry{
			{FirstChunk: 1, SamplesPerChunk: 4, SampleDescId: 1},
			{FirstChunk: 3, SamplesPerChunk: 2, SampleDescId: 1},
		}}
		raw := mustMarshal(t, want)
		var strict, got SampleToChunk
		sn, serr := strict.Unmarshal(raw, 8)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 8)
		if err != nil || missing != 0 || n != sn || !sampleToChunkEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
	})

	t.Run("stsz", func(t *testing.T) {
		t.Parallel()
		want := SampleSize{Entries: []uint32{10, 20, 30}}
		raw := mustMarshal(t, want)
		var strict, got SampleSize
		sn, serr := strict.Unmarshal(raw, 4)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 4)
		if err != nil || missing != 0 || n != sn || !sampleSizeEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
	})

	t.Run("stsz uniform", func(t *testing.T) {
		t.Parallel()
		want := SampleSize{SampleSize: 512}
		raw := append(mustMarshal(t, want), 0x00, 0x00, 0x00, 0x01)
		var strict, got SampleSize
		sn, serr := strict.Unmarshal(raw, 0)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 0)
		if err != nil || missing != 0 || n != sn || n != 16 || !sampleSizeEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
		if got.SampleSize != 512 || got.Entries != nil {
			t.Fatalf("uniform size = %+v", got)
		}
	})

	t.Run("stco", func(t *testing.T) {
		t.Parallel()
		want := ChunkOffset{Entries: []uint32{0x100, 0x240}}
		raw := mustMarshal(t, want)
		var strict, got ChunkOffset
		sn, serr := strict.Unmarshal(raw, 16)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 16)
		if err != nil || missing != 0 || n != sn || !chunkOffsetEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
	})

	t.Run("stss", func(t *testing.T) {
		t.Parallel()
		want := SyncSample{Entries: []uint32{1, 48}}
		raw := mustMarshal(t, want)
		var strict, got SyncSample
		sn, serr := strict.Unmarshal(raw, 0)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 0)
		if err != nil || missing != 0 || n != sn || !syncSampleEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
	})

	t.Run("ctts", func(t *testing.T) {
		t.Parallel()
		want := CompositionOffset{Entries: []CompositionOffsetEntry{
			{Count: 2, Offset: 10},
			{Count: 1, Offset: 0},
		}}
		raw := mustMarshal(t, want)
		var strict, got CompositionOffset
		sn, serr := strict.Unmarshal(raw, 0)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 0)
		if err != nil || missing != 0 || n != sn || !compositionEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
		if got.Entries[0].OffsetS != 0 {
			t.Fatalf("version 0 OffsetS = %d", got.Entries[0].OffsetS)
		}
	})

	t.Run("ftyp", func(t *testing.T) {
		t.Parallel()
		want := FileType{
			MajorBrand:   fourCC("isom"),
			MinorVersion: 0x01020304,
			CompatibleBrands: []uint32{
				fourCC("isom"),
				fourCC("iso2"),
			},
		}
		raw := mustMarshal(t, want)
		var strict, got FileType
		sn, serr := strict.Unmarshal(raw, 64)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		n, missing, err := got.UnmarshalPrefix(raw, 64)
		if err != nil || missing != 0 || n != sn || !fileTypeEqual(got, strict) {
			t.Fatalf("prefix n=%d missing=%d err=%v got=%+v, strict n=%d %+v", n, missing, err, got, sn, strict)
		}
	})
}

// TestUnmarshalPrefixCutEntry fails if a table sliced inside an entry keeps
// that partial entry or reports the wrong number of missing bytes.
func TestUnmarshalPrefixCutEntry(t *testing.T) {
	t.Parallel()

	t.Run("stts", func(t *testing.T) {
		t.Parallel()
		full := TimeToSample{Entries: []TimeToSampleEntry{
			{Count: 1, Duration: 1000},
			{Count: 2, Duration: 3000},
		}}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, LenTimeToSampleEntry)
		var got TimeToSample
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+LenTimeToSampleEntry {
			t.Fatalf("n=%d missing=%d, cut=%d full=%d", n, missing, len(cut), len(raw))
		}
		if len(got.Entries) != 1 || got.Entries[0] != full.Entries[0] {
			t.Fatalf("entries = %+v", got.Entries)
		}
	})

	t.Run("stsc", func(t *testing.T) {
		t.Parallel()
		full := SampleToChunk{Entries: []SampleToChunkEntry{
			{FirstChunk: 1, SamplesPerChunk: 4, SampleDescId: 1},
			{FirstChunk: 3, SamplesPerChunk: 2, SampleDescId: 2},
		}}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, LenSampleToChunkEntry)
		var got SampleToChunk
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+LenSampleToChunkEntry {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if len(got.Entries) != 1 || got.Entries[0] != full.Entries[0] {
			t.Fatalf("entries = %+v", got.Entries)
		}
	})

	t.Run("stsz", func(t *testing.T) {
		t.Parallel()
		full := SampleSize{Entries: []uint32{10, 20, 30}}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, 4)
		var got SampleSize
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 20+8 {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if len(got.Entries) != 2 || got.Entries[0] != 10 || got.Entries[1] != 20 {
			t.Fatalf("entries = %+v", got.Entries)
		}
	})

	t.Run("stco", func(t *testing.T) {
		t.Parallel()
		full := ChunkOffset{Entries: []uint32{0x100, 0x240}}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, 4)
		var got ChunkOffset
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+4 {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if len(got.Entries) != 1 || got.Entries[0] != 0x100 {
			t.Fatalf("entries = %+v", got.Entries)
		}
	})

	t.Run("stss", func(t *testing.T) {
		t.Parallel()
		full := SyncSample{Entries: []uint32{1, 48}}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, 4)
		var got SyncSample
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+4 {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if len(got.Entries) != 1 || got.Entries[0] != 1 {
			t.Fatalf("entries = %+v", got.Entries)
		}
	})

	t.Run("ctts", func(t *testing.T) {
		t.Parallel()
		full := CompositionOffset{
			Version: 1,
			Entries: []CompositionOffsetEntry{
				{Count: 2, Offset: signedOffset(-10)},
				{Count: 1, Offset: 5},
			},
		}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, LenCompositionOffsetEntry)
		var got CompositionOffset
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+LenCompositionOffsetEntry {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if got.Version != 1 || len(got.Entries) != 1 {
			t.Fatalf("got = %+v", got)
		}
		if got.Entries[0].Count != 2 || got.Entries[0].OffsetS != -10 {
			t.Fatalf("entry = %+v", got.Entries[0])
		}
	})

	t.Run("ftyp", func(t *testing.T) {
		t.Parallel()
		full := FileType{
			MajorBrand:   fourCC("isom"),
			MinorVersion: 1,
			CompatibleBrands: []uint32{
				fourCC("isom"),
				fourCC("iso2"),
				fourCC("mp41"),
			},
		}
		raw := mustMarshal(t, full)
		cut := cutMiddle(raw, 4)
		var got FileType
		n, missing, err := got.UnmarshalPrefix(cut, 0)
		if err != nil {
			t.Fatalf("UnmarshalPrefix: %v", err)
		}
		if missing != len(raw)-len(cut) || n != 16+8 {
			t.Fatalf("n=%d missing=%d", n, missing)
		}
		if got.MajorBrand != full.MajorBrand || got.MinorVersion != full.MinorVersion {
			t.Fatalf("header = %+v", got)
		}
		if len(got.CompatibleBrands) != 2 || got.CompatibleBrands[0] != fourCC("isom") || got.CompatibleBrands[1] != fourCC("iso2") {
			t.Fatalf("brands = %x", got.CompatibleBrands)
		}
	})
}

// TestUnmarshalPrefixShortHeader fails if a box shorter than its fixed
// header panics or reports a missing count that ignores the unread header.
func TestUnmarshalPrefixShortHeader(t *testing.T) {
	t.Parallel()

	raw := mustMarshal(t, SampleSize{SampleSize: 512})
	cut := raw[:14]
	var sz SampleSize
	n, missing, err := sz.UnmarshalPrefix(cut, 0)
	if err != nil || n != 12 || missing != len(raw)-len(cut) || sz.SampleSize != 0 {
		t.Fatalf("stsz n=%d missing=%d err=%v size=%d", n, missing, err, sz.SampleSize)
	}

	var stts TimeToSample
	n, missing, err = stts.UnmarshalPrefix(nil, 0)
	if err != nil || n != 0 || missing != prefixHeader || stts.Entries != nil {
		t.Fatalf("stts n=%d missing=%d err=%v", n, missing, err)
	}

	var ft FileType
	n, missing, err = ft.UnmarshalPrefix(nil, 0)
	if err != nil || n != 0 || missing != prefixHeader || ft.CompatibleBrands != nil {
		t.Fatalf("ftyp n=%d missing=%d err=%v", n, missing, err)
	}
}

// TestUnmarshalPrefixCTTSVersion1 fails if a version 1 ctts table leaves
// OffsetS at zero for a negative composition offset.
func TestUnmarshalPrefixCTTSVersion1(t *testing.T) {
	t.Parallel()

	full := CompositionOffset{
		Version: 1,
		Flags:   0x11,
		Entries: []CompositionOffsetEntry{
			{Count: 2, Offset: signedOffset(-10)},
			{Count: 4, Offset: signedOffset(5)},
			{Count: 1, Offset: signedOffset(-1)},
		},
	}
	raw := mustMarshal(t, full)
	var strict CompositionOffset
	sn, serr := strict.Unmarshal(raw, 12)
	if serr != nil {
		t.Fatalf("Unmarshal: %v", serr)
	}
	if strict.Version != 1 || strict.Entries[0].OffsetS != 0 || strict.Entries[2].OffsetS != 0 {
		t.Fatalf("strict Unmarshal filled OffsetS: %+v", strict.Entries)
	}
	if strict.Entries[0].Offset != signedOffset(-10) || strict.Entries[1].Offset != 5 {
		t.Fatalf("strict offsets = %+v", strict.Entries)
	}

	var got CompositionOffset
	n, missing, err := got.UnmarshalPrefix(raw, 12)
	if err != nil || missing != 0 || n != sn {
		t.Fatalf("n=%d missing=%d err=%v strict n=%d", n, missing, err, sn)
	}
	if got.Version != 1 || got.Flags != 0x11 || len(got.Entries) != 3 {
		t.Fatalf("got = %+v", got)
	}
	wantS := []int32{-10, 5, -1}
	for i, want := range wantS {
		if got.Entries[i].Count != full.Entries[i].Count || got.Entries[i].Offset != full.Entries[i].Offset || got.Entries[i].OffsetS != want {
			t.Fatalf("entry %d = %+v, want OffsetS %d", i, got.Entries[i], want)
		}
	}
	off, sz := got.Pos()
	if off != 12 || sz != len(raw) {
		t.Fatalf("pos = %d,%d", off, sz)
	}
}

// TestStrictUnmarshalSameErrors fails if a short table no longer returns the
// strict parse error, or if Unmarshal starts filling OffsetS.
func TestStrictUnmarshalSameErrors(t *testing.T) {
	t.Parallel()

	t.Run("stts", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, TimeToSample{Entries: []TimeToSampleEntry{
			{Count: 1, Duration: 1000},
			{Count: 2, Duration: 3000},
		}})
		assertStrictCut(t, raw, func(cut []byte) (int, error) {
			var got TimeToSample
			return got.Unmarshal(cut, 0)
		}, "mp4io: parse error: TimeToSampleEntry:16", 16)
	})

	t.Run("stsc", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, SampleToChunk{Entries: []SampleToChunkEntry{
			{FirstChunk: 1, SamplesPerChunk: 1, SampleDescId: 1},
			{FirstChunk: 2, SamplesPerChunk: 1, SampleDescId: 1},
		}})
		assertStrictCut(t, raw, func(cut []byte) (int, error) {
			var got SampleToChunk
			return got.Unmarshal(cut, 0)
		}, "mp4io: parse error: SampleToChunkEntry:16", 16)
	})

	t.Run("stsz", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, SampleSize{Entries: []uint32{10, 20}})
		assertStrictCut(t, raw, func(cut []byte) (int, error) {
			var got SampleSize
			return got.Unmarshal(cut, 0)
		}, "mp4io: parse error: uint32:20", 20)
	})

	t.Run("stco", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, ChunkOffset{Entries: []uint32{1, 2}})
		assertStrictCut(t, raw, func(cut []byte) (int, error) {
			var got ChunkOffset
			return got.Unmarshal(cut, 0)
		}, "mp4io: parse error: uint32:16", 16)
	})

	t.Run("stss", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, SyncSample{Entries: []uint32{1, 2}})
		assertStrictCut(t, raw, func(cut []byte) (int, error) {
			var got SyncSample
			return got.Unmarshal(cut, 0)
		}, "mp4io: parse error: uint32:16", 16)
	})

	t.Run("ctts", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, CompositionOffset{
			Version: 1,
			Entries: []CompositionOffsetEntry{
				{Count: 1, Offset: signedOffset(-10)},
				{Count: 1, Offset: 4},
			},
		})
		cut := cutMiddle(raw, LenCompositionOffsetEntry)
		var got CompositionOffset
		n, err := got.Unmarshal(cut, 0)
		if err == nil || err.Error() != "mp4io: parse error: CompositionOffsetEntry:16" || n != 16 {
			t.Fatalf("Unmarshal n=%d err=%v", n, err)
		}
		for _, entry := range got.Entries {
			if entry.OffsetS != 0 {
				t.Fatalf("strict Unmarshal set OffsetS %d", entry.OffsetS)
			}
		}
	})

	t.Run("ftyp", func(t *testing.T) {
		t.Parallel()
		raw := mustMarshal(t, FileType{
			MajorBrand:       fourCC("isom"),
			MinorVersion:     1,
			CompatibleBrands: []uint32{fourCC("isom"), fourCC("mp41")},
		})
		cut := cutMiddle(raw, 4)
		var strict FileType
		sn, serr := strict.Unmarshal(cut, 0)
		if serr != nil {
			t.Fatalf("Unmarshal: %v", serr)
		}
		if sn != 20 || len(strict.CompatibleBrands) != 1 || strict.CompatibleBrands[0] != fourCC("isom") {
			t.Fatalf("strict n=%d brands=%x", sn, strict.CompatibleBrands)
		}
		again := mustMarshal(t, FileType{
			MajorBrand:       fourCC("isom"),
			MinorVersion:     1,
			CompatibleBrands: []uint32{fourCC("isom"), fourCC("mp41")},
		})
		if !bytes.Equal(again, raw) {
			t.Fatalf("ftyp bytes changed")
		}
	})
}

func assertStrictCut(t *testing.T, raw []byte, parse func([]byte) (int, error), wantErr string, wantN int) {
	t.Helper()
	cut := raw[:len(raw)-1]
	n, err := parse(cut)
	if err == nil || err.Error() != wantErr || n != wantN {
		t.Fatalf("Unmarshal n=%d err=%v, want n=%d err=%s", n, err, wantN, wantErr)
	}
}

func timeToSampleEqual(a, b TimeToSample) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.AtomPos != b.AtomPos || len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func sampleToChunkEqual(a, b SampleToChunk) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.AtomPos != b.AtomPos || len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func chunkOffsetEqual(a, b ChunkOffset) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.AtomPos != b.AtomPos || len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func syncSampleEqual(a, b SyncSample) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.AtomPos != b.AtomPos || len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func compositionEqual(a, b CompositionOffset) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.AtomPos != b.AtomPos || len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func sampleSizeEqual(a, b SampleSize) bool {
	if a.Version != b.Version || a.Flags != b.Flags || a.SampleSize != b.SampleSize || a.AtomPos != b.AtomPos {
		return false
	}
	if len(a.Entries) != len(b.Entries) {
		return false
	}
	for i := range a.Entries {
		if a.Entries[i] != b.Entries[i] {
			return false
		}
	}
	return true
}

func fileTypeEqual(a, b FileType) bool {
	if a.MajorBrand != b.MajorBrand || a.MinorVersion != b.MinorVersion || a.AtomPos != b.AtomPos {
		return false
	}
	if len(a.CompatibleBrands) != len(b.CompatibleBrands) {
		return false
	}
	for i := range a.CompatibleBrands {
		if a.CompatibleBrands[i] != b.CompatibleBrands[i] {
			return false
		}
	}
	return true
}

func fourCC(s string) uint32 {
	return pio.U32BE([]byte(s))
}

func signedOffset(v int32) uint32 {
	return uint32(v)
}
