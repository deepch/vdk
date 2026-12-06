package mkvio

import (
	"encoding/binary"
	"math"
)

// AppendID appends an element ID (with its marker bits).
func AppendID(b []byte, id uint32) []byte {
	switch {
	case id >= 1<<24:
		return append(b, byte(id>>24), byte(id>>16), byte(id>>8), byte(id))
	case id >= 1<<16:
		return append(b, byte(id>>16), byte(id>>8), byte(id))
	case id >= 1<<8:
		return append(b, byte(id>>8), byte(id))
	}
	return append(b, byte(id))
}

// SizeLen returns the shortest coded length of an element size.
func SizeLen(size int64) int {
	n := 1
	// all-ones is reserved for the unknown size, hence the -1
	for n < 8 && uint64(size) >= 1<<(7*n)-1 {
		n++
	}
	return n
}

// AppendSize appends an element size in its shortest form.
func AppendSize(b []byte, size int64) []byte {
	return AppendSizeN(b, size, SizeLen(size))
}

// AppendSizeN appends an element size coded on exactly n bytes, so that it
// can be rewritten in place later.
func AppendSizeN(b []byte, size int64, n int) []byte {
	v := uint64(size) | 1<<(7*n)
	for i := n - 1; i >= 0; i-- {
		b = append(b, byte(v>>(8*i)))
	}
	return b
}

// AppendUnknownSize appends the 8-byte unknown size.
func AppendUnknownSize(b []byte) []byte {
	return append(b, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
}

// AppendHeader appends an element ID and size.
func AppendHeader(b []byte, id uint32, size int64) []byte {
	return AppendSize(AppendID(b, id), size)
}

// AppendUint appends an unsigned integer element.
func AppendUint(b []byte, id uint32, v uint64) []byte {
	n := 1
	for n < 8 && v >= 1<<(8*n) {
		n++
	}
	b = AppendHeader(b, id, int64(n))
	for i := n - 1; i >= 0; i-- {
		b = append(b, byte(v>>(8*i)))
	}
	return b
}

// AppendFloat appends an 8-byte float element.
func AppendFloat(b []byte, id uint32, v float64) []byte {
	b = AppendHeader(b, id, 8)
	return binary.BigEndian.AppendUint64(b, math.Float64bits(v))
}

// AppendString appends a string element.
func AppendString(b []byte, id uint32, s string) []byte {
	return append(AppendHeader(b, id, int64(len(s))), s...)
}

// AppendBinary appends a binary element.
func AppendBinary(b []byte, id uint32, data []byte) []byte {
	return append(AppendHeader(b, id, int64(len(data))), data...)
}

// AppendMaster appends a master element with already coded children.
func AppendMaster(b []byte, id uint32, children []byte) []byte {
	return append(AppendHeader(b, id, int64(len(children))), children...)
}

// AppendVoid appends a Void element that takes exactly n bytes (n >= 2).
func AppendVoid(b []byte, n int) []byte {
	b = append(b, byte(Void))
	if n-2 < 127 {
		b = AppendSizeN(b, int64(n-2), 1)
		return append(b, make([]byte, n-2)...)
	}
	b = AppendSizeN(b, int64(n-9), 8)
	return append(b, make([]byte, n-9)...)
}
