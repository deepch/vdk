package fmp4io

import (
	"github.com/deepch/vdk/utils/bits/pio"
)

// G.711 sample entries. ISO/IEC 14496-12 has no G.711 entry; these are
// the QuickTime sound sample descriptions that ffmpeg, Apple and most
// players read in .mp4 as well: no extension boxes, the format alone
// names the codec.
const (
	ALAW = Tag(0x616c6177) // 'alaw', G.711 A-law
	ULAW = Tag(0x756c6177) // 'ulaw', G.711 mu-law
)

// G711Desc is an 'alaw' or 'ulaw' AudioSampleEntry (version 0).
type G711Desc struct {
	Format           Tag // ALAW or ULAW
	DataRefIdx       uint16
	NumberOfChannels uint16
	SampleSize       uint16
	SampleRate       float64
	Unknowns         []Atom
	AtomPos
}

func (a G711Desc) Tag() Tag { return a.Format }

func (a G711Desc) Marshal(b []byte) (n int) {
	pio.PutU32BE(b[4:], uint32(a.Format))
	n += a.marshal(b[8:]) + 8
	pio.PutU32BE(b[0:], uint32(n))
	return
}

func (a G711Desc) marshal(b []byte) (n int) {
	n += 6 // reserved
	pio.PutU16BE(b[n:], a.DataRefIdx)
	n += 2
	n += 8 // version, revision level, vendor
	pio.PutU16BE(b[n:], a.NumberOfChannels)
	n += 2
	pio.PutU16BE(b[n:], a.SampleSize)
	n += 2
	n += 4 // compression id, packet size
	PutFixed32(b[n:], a.SampleRate)
	n += 4
	for _, atom := range a.Unknowns {
		n += atom.Marshal(b[n:])
	}
	return
}

func (a G711Desc) Len() (n int) {
	n = 8 + 6 + 2 + 8 + 2 + 2 + 4 + 4
	for _, atom := range a.Unknowns {
		n += atom.Len()
	}
	return
}

func (a *G711Desc) Unmarshal(b []byte, offset int) (n int, err error) {
	(&a.AtomPos).setPos(offset, len(b))
	if len(b) < 36 {
		err = parseErr("G711Desc", offset, err)
		return
	}
	a.Format = Tag(pio.U32BE(b[4:]))
	n += 8 + 6
	a.DataRefIdx = pio.U16BE(b[n:])
	n += 2 + 8
	a.NumberOfChannels = pio.U16BE(b[n:])
	n += 2
	a.SampleSize = pio.U16BE(b[n:])
	n += 2 + 4
	a.SampleRate = GetFixed32(b[n:])
	n += 4
	for n+8 <= len(b) {
		size := int(pio.U32BE(b[n:]))
		if size < 8 || len(b) < n+size {
			err = parseErr("TagSizeInvalid", n+offset, err)
			return
		}
		atom := &Dummy{Tag_: Tag(pio.U32BE(b[n+4:])), Data: b[n : n+size]}
		if _, err = atom.Unmarshal(b[n:n+size], offset+n); err != nil {
			return
		}
		a.Unknowns = append(a.Unknowns, atom)
		n += size
	}
	return
}

func (a G711Desc) Children() []Atom { return a.Unknowns }
