package mp4io

import (
	"math"

	"github.com/deepch/vdk/utils/bits/pio"
)

// CO64 is the box type of a 64-bit chunk offset table.
const CO64 = Tag(0x636f3634)

// ChunkOffset64 is a co64 box. Each entry is a chunk file offset in bytes.
type ChunkOffset64 struct {
	Version uint8
	Flags   uint32
	Entries []uint64
	AtomPos
}

func (self ChunkOffset64) Tag() Tag {
	return CO64
}

func (self ChunkOffset64) Marshal(b []byte) (n int) {
	pio.PutU32BE(b[4:], uint32(CO64))
	n += self.marshal(b[8:]) + 8
	pio.PutU32BE(b[0:], uint32(n))
	return
}

func (self ChunkOffset64) marshal(b []byte) (n int) {
	pio.PutU8(b[n:], self.Version)
	n += 1
	pio.PutU24BE(b[n:], self.Flags)
	n += 3
	pio.PutU32BE(b[n:], uint32(len(self.Entries)))
	n += 4
	for _, entry := range self.Entries {
		pio.PutU64BE(b[n:], entry)
		n += 8
	}
	return
}

func (self ChunkOffset64) Len() (n int) {
	n += 8
	n += 1
	n += 3
	n += 4
	n += 8 * len(self.Entries)
	return
}

func (self *ChunkOffset64) Unmarshal(b []byte, offset int) (n int, err error) {
	(&self.AtomPos).setPos(offset, len(b))
	n += 8
	if len(b) < n+1 {
		err = parseErr("Version", n+offset, err)
		return
	}
	self.Version = pio.U8(b[n:])
	n += 1
	if len(b) < n+3 {
		err = parseErr("Flags", n+offset, err)
		return
	}
	self.Flags = pio.U24BE(b[n:])
	n += 3
	if len(b) < n+4 {
		err = parseErr("entry_count", n+offset, err)
		return
	}
	count := pio.U32BE(b[n:])
	n += 4
	if count > 0 && int64(count) > int64(math.MaxInt)/8 {
		err = parseErr("len", n+offset, err)
		return
	}
	need := int(count) * 8
	if len(b) < n+need {
		err = parseErr("uint64", n+offset, err)
		return
	}
	self.Entries = make([]uint64, count)
	for i := range self.Entries {
		self.Entries[i] = pio.U64BE(b[n:])
		n += 8
	}
	return
}

func (self ChunkOffset64) Children() (r []Atom) {
	return
}
