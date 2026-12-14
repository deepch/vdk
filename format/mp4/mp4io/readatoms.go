package mp4io

import (
	"io"
	"math"

	"github.com/deepch/vdk/utils/bits/pio"
)

// AtomReadOptions controls ReadAtoms.
type AtomReadOptions struct {
	// MaxBoxSize is the declared box size ceiling in bytes. 0 means no ceiling.
	MaxBoxSize uint64
	// SkipMdat skips reading an mdat body.
	SkipMdat bool
}

// FileBox is a top-level box whose original header bytes are kept.
// Body is empty when the body was not read.
type FileBox struct {
	Header       []byte
	Body         []byte
	Tag_         Tag
	DeclaredSize uint64
	AtomPos
}

func (self FileBox) Children() []Atom { return nil }

func (self FileBox) Tag() Tag { return self.Tag_ }

func (self FileBox) Len() int { return len(self.Header) + len(self.Body) }

func (self FileBox) Marshal(dst []byte) int {
	n := copy(dst, self.Header)
	n += copy(dst[n:], self.Body)
	return n
}

func (self *FileBox) Unmarshal(buf []byte, offset int) (int, error) {
	(&self.AtomPos).setPos(offset, len(buf))
	self.Header = append([]byte(nil), buf...)
	self.DeclaredSize = uint64(len(buf))
	if len(buf) >= 8 {
		self.Tag_ = Tag(pio.U32BE(buf[4:8]))
	}
	return len(buf), nil
}

var _ Atom = (*FileBox)(nil)

// ReadAtoms reads top-level MP4 boxes from r.
// MaxBoxSize is the declared box size ceiling in bytes; 0 means no ceiling.
// SkipMdat skips reading an mdat body.
// A 32-bit size of 0 runs the box to the end of the parent or file.
// A 32-bit size of 1 reads the 64-bit largesize after the type.
func ReadAtoms(r io.ReadSeeker, opt AtomReadOptions) (atoms []Atom, err error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	end, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if _, err = r.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}

	for {
		offset, err := r.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		if offset >= end {
			return atoms, nil
		}

		hdr := make([]byte, 8)
		if _, err = io.ReadFull(r, hdr); err != nil {
			if err == io.EOF {
				return atoms, nil
			}
			return nil, err
		}

		size32 := pio.U32BE(hdr[0:4])
		tag := Tag(pio.U32BE(hdr[4:8]))
		header := append([]byte(nil), hdr...)
		var total uint64
		switch size32 {
		case 0:
			if end < offset {
				return nil, parseErr("len", int(offset), nil)
			}
			total = uint64(end - offset)
			if total < 8 {
				return nil, parseErr("len", int(offset), nil)
			}
		case 1:
			large := make([]byte, 8)
			if _, err = io.ReadFull(r, large); err != nil {
				return nil, err
			}
			total = pio.U64BE(large)
			if total < 16 {
				return nil, parseErr("largesize", int(offset), nil)
			}
			header = append(header, large...)
		default:
			if size32 < 8 {
				return nil, parseErr("len", int(offset), nil)
			}
			total = uint64(size32)
		}
		if opt.MaxBoxSize != 0 && total > opt.MaxBoxSize {
			return nil, parseErr("len", intCeiling(opt.MaxBoxSize), nil)
		}

		box := &FileBox{
			Header:       header,
			Tag_:         tag,
			DeclaredSize: total,
		}
		if total <= uint64(math.MaxInt) {
			(&box.AtomPos).setPos(int(offset), int(total))
		} else {
			(&box.AtomPos).setPos(int(offset), 0)
		}

		if (tag == MOOV || tag == MOOF) && len(header) == 8 {
			var atom Atom
			atom, err = readContainer(r, tag, header, offset, end, total)
			if err != nil {
				return nil, err
			}
			atoms = append(atoms, atom)
			continue
		}

		if tag == MDAT && !opt.SkipMdat {
			if err = readBoxBody(r, box); err != nil {
				return nil, err
			}
			atoms = append(atoms, box)
			continue
		}

		if err = seekBoxEnd(r, offset, end, total); err != nil {
			return nil, err
		}
		atoms = append(atoms, box)
	}
}

func readContainer(r io.ReadSeeker, tag Tag, header []byte, offset, end int64, total uint64) (Atom, error) {
	dest, ok := boxEnd(offset, total)
	if !ok {
		return nil, parseErr("len", int(offset), nil)
	}
	if dest > end || total > uint64(math.MaxInt) {
		return nil, parseErr("len", int(offset), nil)
	}
	buf := make([]byte, int(total))
	copy(buf, header)
	if _, err := io.ReadFull(r, buf[len(header):]); err != nil {
		return nil, err
	}
	var atom Atom
	switch tag {
	case MOOV:
		atom = &Movie{}
	case MOOF:
		atom = &MovieFrag{}
	default:
		return nil, parseErr("tag", int(offset), nil)
	}
	if _, err := atom.Unmarshal(buf, int(offset)); err != nil {
		return nil, err
	}
	return atom, nil
}

func intCeiling(n uint64) int {
	if n > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(n)
}

func boxEnd(offset int64, total uint64) (int64, bool) {
	if total > uint64(math.MaxInt64) || offset > math.MaxInt64-int64(total) {
		return 0, false
	}
	return offset + int64(total), true
}

func seekBoxEnd(r io.ReadSeeker, offset, end int64, total uint64) error {
	dest, ok := boxEnd(offset, total)
	if !ok {
		return parseErr("len", int(offset), nil)
	}
	if dest > end {
		dest = end
	}
	_, err := r.Seek(dest, io.SeekStart)
	return err
}

func readBoxBody(r io.ReadSeeker, box *FileBox) error {
	bodyLen := box.DeclaredSize - uint64(len(box.Header))
	if bodyLen > uint64(math.MaxInt) {
		return parseErr("len", box.Offset, nil)
	}
	if bodyLen == 0 {
		return nil
	}
	body := make([]byte, int(bodyLen))
	if _, err := io.ReadFull(r, body); err != nil {
		return err
	}
	box.Body = body
	return nil
}
