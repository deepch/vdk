package mp4io

import (
	"io"
	"math"

	"github.com/deepch/vdk/utils/bits/pio"
)

// BoxSpan is one top-level box located by ScanBoxes.
// Offset is the position of the first header byte.
// Size is the declared box size. When SizeIsEOF is set, Size is the bytes
// from Offset through fileSize. When HeaderOnly is set, Size is that same
// tail and HeaderSize is how many of those bytes belong to the header.
type BoxSpan struct {
	Offset     int64
	Size       int64
	HeaderSize int
	Tag        Tag
	SizeIsEOF  bool // header size was 0; Size is the rest of the file
	Truncated  bool // declared Size extends past fileSize
	HeaderOnly bool // fewer than 8 bytes left, or the 8 largesize bytes are missing
}

// ScanBoxes reads top-level box headers from offset 0 through fileSize.
// It does not read box bodies, and it has no declared-size ceiling.
// A 32-bit size of 0 covers the rest of the file and sets SizeIsEOF.
// A 32-bit size of 1 reads the 64-bit largesize when those 8 bytes are present.
// A declared size past fileSize sets Truncated on that box and stops the walk.
// A short tail appends one HeaderOnly span and returns a nil error.
// An error from r is returned with the spans already found.
func ScanBoxes(r io.ReaderAt, fileSize int64) ([]BoxSpan, error) {
	if fileSize < 0 {
		return nil, parseErr("len", 0, nil)
	}
	var spans []BoxSpan
	var off int64
	for off < fileSize {
		remain := fileSize - off
		if remain < 8 {
			spans = append(spans, BoxSpan{
				Offset:     off,
				Size:       remain,
				HeaderSize: int(remain),
				HeaderOnly: true,
			})
			return spans, nil
		}

		hdr := make([]byte, 8)
		if err := readFullAt(r, hdr, off); err != nil {
			return spans, err
		}
		size32 := pio.U32BE(hdr[0:4])
		tag := Tag(pio.U32BE(hdr[4:8]))
		switch size32 {
		case 0:
			spans = append(spans, BoxSpan{
				Offset:     off,
				Size:       remain,
				HeaderSize: 8,
				Tag:        tag,
				SizeIsEOF:  true,
			})
			return spans, nil
		case 1:
			if remain < 16 {
				spans = append(spans, BoxSpan{
					Offset:     off,
					Size:       remain,
					HeaderSize: 8,
					Tag:        tag,
					HeaderOnly: true,
				})
				return spans, nil
			}
			large := make([]byte, 8)
			if err := readFullAt(r, large, off+8); err != nil {
				return spans, err
			}
			raw := pio.U64BE(large)
			if raw < 16 || raw > uint64(math.MaxInt64) {
				return spans, parseErr("largesize", intOffset(off), nil)
			}
			total := int64(raw)
			span := BoxSpan{
				Offset:     off,
				Size:       total,
				HeaderSize: 16,
				Tag:        tag,
			}
			if !spanFits(off, total, fileSize) {
				span.Truncated = true
				spans = append(spans, span)
				return spans, nil
			}
			spans = append(spans, span)
			off += total
		default:
			if size32 < 8 {
				return spans, parseErr("len", intOffset(off), nil)
			}
			total := int64(size32)
			span := BoxSpan{
				Offset:     off,
				Size:       total,
				HeaderSize: 8,
				Tag:        tag,
			}
			if !spanFits(off, total, fileSize) {
				span.Truncated = true
				spans = append(spans, span)
				return spans, nil
			}
			spans = append(spans, span)
			off += total
		}
	}
	return spans, nil
}

func readFullAt(r io.ReaderAt, buf []byte, off int64) error {
	n, err := r.ReadAt(buf, off)
	if n == len(buf) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func spanFits(off, size, fileSize int64) bool {
	if size < 0 || off > math.MaxInt64-size {
		return false
	}
	return off+size <= fileSize
}

func intOffset(off int64) int {
	if off < 0 || off > int64(math.MaxInt) {
		return math.MaxInt
	}
	return int(off)
}
