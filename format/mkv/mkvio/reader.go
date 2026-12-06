package mkvio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

var (
	// ErrInvalidID is returned for an element ID with a bad length marker.
	ErrInvalidID = errors.New("mkvio: invalid element ID")
	// ErrInvalidSize is returned for an element size with a bad length marker.
	ErrInvalidSize = errors.New("mkvio: invalid element size")
)

// Header is the ID and size of an EBML element.
type Header struct {
	ID      uint32
	Size    int64 // UnknownSize when the end is not coded
	Pos     int64 // offset of the ID
	DataPos int64 // offset of the data
}

// End returns the offset just past the element, or -1 for an unknown size.
func (h Header) End() int64 {
	if h.Size == UnknownSize {
		return -1
	}
	return h.DataPos + h.Size
}

// Reader reads EBML elements and keeps track of the read offset. Skips use
// Seek when the underlying reader is an io.Seeker.
type Reader struct {
	r   io.Reader
	s   io.Seeker
	pos int64
	buf [8]byte
}

// NewReader returns a Reader that starts counting offsets at zero.
func NewReader(r io.Reader) *Reader {
	rd := &Reader{r: r}
	if s, ok := r.(io.Seeker); ok {
		if pos, err := s.Seek(0, io.SeekCurrent); err == nil {
			rd.s, rd.pos = s, pos
		}
	}
	return rd
}

// Pos returns the offset of the next byte to read.
func (r *Reader) Pos() int64 { return r.pos }

func (r *Reader) read(b []byte) error {
	n, err := io.ReadFull(r.r, b)
	r.pos += int64(n)
	return err
}

// ReadHeader reads an element ID and size. It returns io.EOF only when the
// input ends exactly at an element boundary.
func (r *Reader) ReadHeader() (h Header, err error) {
	h.Pos = r.pos
	if err = r.read(r.buf[:1]); err != nil {
		return
	}
	n := vintLen(r.buf[0])
	if n == 0 || n > 4 {
		return h, fmt.Errorf("%w 0x%02X at offset %d", ErrInvalidID, r.buf[0], h.Pos)
	}
	if err = r.read(r.buf[1:n]); err != nil {
		return h, unexpected(err)
	}
	for _, c := range r.buf[:n] {
		h.ID = h.ID<<8 | uint32(c)
	}
	if err = r.read(r.buf[:1]); err != nil {
		return h, unexpected(err)
	}
	n = vintLen(r.buf[0])
	if n == 0 {
		return h, fmt.Errorf("%w for element 0x%X at offset %d", ErrInvalidSize, h.ID, h.Pos)
	}
	if err = r.read(r.buf[1:n]); err != nil {
		return h, unexpected(err)
	}
	h.Size = decodeSize(r.buf[:n])
	h.DataPos = r.pos
	return h, nil
}

// ReadData reads the data of an element of at most max bytes.
func (r *Reader) ReadData(h Header, max int64) ([]byte, error) {
	if h.Size == UnknownSize {
		return nil, fmt.Errorf("mkvio: element 0x%X at offset %d has an unknown size", h.ID, h.Pos)
	}
	if h.Size > max {
		return nil, fmt.Errorf("mkvio: element 0x%X at offset %d is too large (%d bytes)", h.ID, h.Pos, h.Size)
	}
	b := make([]byte, h.Size)
	if err := r.read(b); err != nil {
		return nil, unexpected(err)
	}
	return b, nil
}

// Skip skips n bytes.
func (r *Reader) Skip(n int64) error {
	if n <= 0 {
		return nil
	}
	if r.s != nil {
		if _, err := r.s.Seek(n, io.SeekCurrent); err != nil {
			return err
		}
		r.pos += n
		return nil
	}
	m, err := io.CopyN(io.Discard, r.r, n)
	r.pos += m
	return unexpected(err)
}

// SkipTo skips forward to the offset end.
func (r *Reader) SkipTo(end int64) error { return r.Skip(end - r.pos) }

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// vintLen returns the length of a variable-size integer from its first byte,
// or 0 when the first byte is zero.
func vintLen(b byte) int {
	for n := 1; n <= 8; n++ {
		if b&(0x80>>(n-1)) != 0 {
			return n
		}
	}
	return 0
}

func decodeSize(b []byte) int64 {
	n := len(b)
	v := uint64(b[0] & (0xFF >> n))
	allOnes := v == uint64(0xFF>>n)
	for _, c := range b[1:] {
		v = v<<8 | uint64(c)
		allOnes = allOnes && c == 0xFF
	}
	if allOnes {
		return UnknownSize
	}
	return int64(v)
}

// ReadVint decodes a variable-size integer (with the marker removed) from
// the start of b and returns it with its length.
func ReadVint(b []byte) (v uint64, n int, err error) {
	if len(b) == 0 {
		return 0, 0, io.ErrUnexpectedEOF
	}
	n = vintLen(b[0])
	if n == 0 {
		return 0, 0, ErrInvalidSize
	}
	if len(b) < n {
		return 0, 0, io.ErrUnexpectedEOF
	}
	v = uint64(b[0] & (0xFF >> n))
	for _, c := range b[1:n] {
		v = v<<8 | uint64(c)
	}
	return v, n, nil
}

// Uint decodes an unsigned integer element.
func Uint(b []byte) (uint64, error) {
	if len(b) > 8 {
		return 0, fmt.Errorf("mkvio: unsigned integer of %d bytes", len(b))
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v, nil
}

// Float decodes a float element (0, 4 or 8 bytes).
func Float(b []byte) (float64, error) {
	switch len(b) {
	case 0:
		return 0, nil
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), nil
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b)), nil
	}
	return 0, fmt.Errorf("mkvio: float of %d bytes", len(b))
}

// String decodes a string element, dropping trailing zero padding.
func String(b []byte) string {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return string(b)
}

// Element is a decoded child of a master element.
type Element struct {
	ID   uint32
	Data []byte
}

// Children splits the data of a master element into its children. Children
// of nested masters stay undecoded in Data.
func Children(b []byte) ([]Element, error) {
	var els []Element
	for len(b) > 0 {
		idLen := vintLen(b[0])
		if idLen == 0 || idLen > 4 || len(b) < idLen {
			return nil, ErrInvalidID
		}
		var id uint32
		for _, c := range b[:idLen] {
			id = id<<8 | uint32(c)
		}
		b = b[idLen:]
		if len(b) == 0 {
			return nil, io.ErrUnexpectedEOF
		}
		sizeLen := vintLen(b[0])
		if sizeLen == 0 || len(b) < sizeLen {
			return nil, ErrInvalidSize
		}
		size := decodeSize(b[:sizeLen])
		b = b[sizeLen:]
		if size == UnknownSize || size > int64(len(b)) {
			return nil, fmt.Errorf("mkvio: element 0x%X overruns its parent", id)
		}
		els = append(els, Element{ID: id, Data: b[:size]})
		b = b[size:]
	}
	return els, nil
}
