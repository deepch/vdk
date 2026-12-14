package mp4io

import (
	"math"

	"github.com/deepch/vdk/utils/bits/pio"
)

const prefixHeader = 16

// UnmarshalPrefix reads a time-to-sample table from a prefix of the box.
// It keeps every entry that fits in b. missing is how many more bytes the
// declared table needs. A full table returns missing 0.
func (self *TimeToSample) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	version, flags, fit, n, missing, err := countedPrefix(b, LenTimeToSampleEntry, offset)
	if len(b) < prefixHeader {
		return n, missing, err
	}
	self.Version = version
	self.Flags = flags
	if err != nil {
		return n, missing, err
	}
	self.Entries = make([]TimeToSampleEntry, fit)
	for i := range self.Entries {
		self.Entries[i] = GetTimeToSampleEntry(b[prefixHeader+i*LenTimeToSampleEntry:])
	}
	return n, missing, nil
}

// UnmarshalPrefix reads a sample-to-chunk table from a prefix of the box.
// It keeps every entry that fits in b. missing is how many more bytes the
// declared table needs. A full table returns missing 0.
func (self *SampleToChunk) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	version, flags, fit, n, missing, err := countedPrefix(b, LenSampleToChunkEntry, offset)
	if len(b) < prefixHeader {
		return n, missing, err
	}
	self.Version = version
	self.Flags = flags
	if err != nil {
		return n, missing, err
	}
	self.Entries = make([]SampleToChunkEntry, fit)
	for i := range self.Entries {
		self.Entries[i] = GetSampleToChunkEntry(b[prefixHeader+i*LenSampleToChunkEntry:])
	}
	return n, missing, nil
}

// UnmarshalPrefix reads a sample-size table from a prefix of the box.
// A non-zero sample size has no per-sample entries. Otherwise it keeps
// every entry that fits in b. missing is how many more bytes the declared
// table needs. A full table returns missing 0.
func (self *SampleSize) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	const sampleSizeAt = 12
	const countAt = 16
	const tableAt = 20
	if len(b) < countAt {
		if len(b) >= sampleSizeAt {
			self.Version = pio.U8(b[8:])
			self.Flags = pio.U24BE(b[9:])
			return sampleSizeAt, countAt - len(b), nil
		}
		return len(b), countAt - len(b), nil
	}
	self.Version = pio.U8(b[8:])
	self.Flags = pio.U24BE(b[9:])
	self.SampleSize = pio.U32BE(b[sampleSizeAt:])
	if self.SampleSize != 0 {
		return countAt, 0, nil
	}
	if len(b) < tableAt {
		return countAt, tableAt - len(b), nil
	}
	count := pio.U32BE(b[countAt:])
	fit, missing, err := fitEntries(len(b)-tableAt, count, 4, offset)
	if err != nil {
		return tableAt, missing, err
	}
	self.Entries = make([]uint32, fit)
	for i := range self.Entries {
		self.Entries[i] = pio.U32BE(b[tableAt+i*4:])
	}
	return tableAt + fit*4, missing, nil
}

// UnmarshalPrefix reads a chunk-offset table from a prefix of the box.
// It keeps every entry that fits in b. missing is how many more bytes the
// declared table needs. A full table returns missing 0.
func (self *ChunkOffset) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	version, flags, fit, n, missing, err := countedPrefix(b, 4, offset)
	if len(b) < prefixHeader {
		return n, missing, err
	}
	self.Version = version
	self.Flags = flags
	if err != nil {
		return n, missing, err
	}
	self.Entries = readU32Entries(b[prefixHeader:], fit)
	return n, missing, nil
}

// UnmarshalPrefix reads a sync-sample table from a prefix of the box.
// It keeps every entry that fits in b. missing is how many more bytes the
// declared table needs. A full table returns missing 0.
func (self *SyncSample) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	version, flags, fit, n, missing, err := countedPrefix(b, 4, offset)
	if len(b) < prefixHeader {
		return n, missing, err
	}
	self.Version = version
	self.Flags = flags
	if err != nil {
		return n, missing, err
	}
	self.Entries = readU32Entries(b[prefixHeader:], fit)
	return n, missing, nil
}

// UnmarshalPrefix reads a composition-offset table from a prefix of the box.
// It keeps every entry that fits in b. Version 1 stores each signed offset
// in OffsetS. missing is how many more bytes the declared table needs.
// A full table returns missing 0.
func (self *CompositionOffset) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	version, flags, fit, n, missing, err := countedPrefix(b, LenCompositionOffsetEntry, offset)
	if len(b) < prefixHeader {
		return n, missing, err
	}
	self.Version = version
	self.Flags = flags
	if err != nil {
		return n, missing, err
	}
	self.Entries = make([]CompositionOffsetEntry, fit)
	for i := range self.Entries {
		at := prefixHeader + i*LenCompositionOffsetEntry
		self.Entries[i] = GetCompositionOffsetEntry(b[at:])
		if self.Version == 1 {
			self.Entries[i].OffsetS = pio.I32BE(b[at+4:])
		}
	}
	return n, missing, nil
}

// UnmarshalPrefix reads a file-type box from a prefix of its bytes.
// Compatible brands that fit completely are stored. When the declared box
// size extends past b, missing is how many bytes are still absent.
// A full box returns missing 0.
func (f *FileType) UnmarshalPrefix(b []byte, offset int) (n int, missing int, err error) {
	f.AtomPos.setPos(offset, len(b))
	declared, short := declaredBoxLen(b)
	if len(b) < prefixHeader {
		missing = prefixHeader - len(b)
		if short && declared-len(b) > missing {
			missing = declared - len(b)
		}
		if len(b) >= 12 {
			f.MajorBrand = pio.U32BE(b[8:])
			return 12, missing, nil
		}
		if len(b) >= 8 {
			return 8, missing, nil
		}
		return len(b), missing, nil
	}
	f.MajorBrand = pio.U32BE(b[8:])
	f.MinorVersion = pio.U32BE(b[12:])
	pos := prefixHeader
	for pos+4 <= len(b) {
		f.CompatibleBrands = append(f.CompatibleBrands, pio.U32BE(b[pos:]))
		pos += 4
	}
	if short {
		return pos, declared - len(b), nil
	}
	return pos, 0, nil
}

func countedPrefix(b []byte, entrySize int, offset int) (version uint8, flags uint32, fit int, n int, missing int, err error) {
	if len(b) < prefixHeader {
		return 0, 0, 0, len(b), prefixHeader - len(b), nil
	}
	version = pio.U8(b[8:])
	flags = pio.U24BE(b[9:])
	count := pio.U32BE(b[12:])
	fit, missing, err = fitEntries(len(b)-prefixHeader, count, entrySize, offset)
	if err != nil {
		return version, flags, 0, prefixHeader, missing, err
	}
	return version, flags, fit, prefixHeader + fit*entrySize, missing, nil
}

func fitEntries(have int, count uint32, entrySize int, offset int) (fit int, missing int, err error) {
	if entrySize <= 0 || (count > 0 && int64(entrySize) > math.MaxInt64/int64(count)) {
		return 0, 0, parseErr("len", offset, nil)
	}
	need := int64(count) * int64(entrySize)
	have64 := int64(have)
	if have64 >= need {
		return int(count), 0, nil
	}
	if have > 0 {
		fit = have / entrySize
	}
	short := need - have64
	if short > int64(math.MaxInt) {
		return 0, 0, parseErr("len", offset, nil)
	}
	return fit, int(short), nil
}

func readU32Entries(b []byte, fit int) []uint32 {
	entries := make([]uint32, fit)
	for i := range entries {
		entries[i] = pio.U32BE(b[i*4:])
	}
	return entries
}

// declaredBoxLen reports a normal 32-bit box size when it extends past b.
// Size 0 and size 1 are not treated as a counted prefix.
func declaredBoxLen(b []byte) (size int, short bool) {
	if len(b) < 4 {
		return 0, false
	}
	raw := pio.U32BE(b)
	if raw < 8 || raw == 1 || uint64(raw) > uint64(math.MaxInt) {
		return 0, false
	}
	if int(raw) <= len(b) {
		return int(raw), false
	}
	return int(raw), true
}
