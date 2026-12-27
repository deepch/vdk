package mp4io

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/deepch/vdk/utils/bits/pio"
)

const freeTag = Tag(0x66726565)

// countingAt counts bytes delivered by ReadAt.
type countingAt struct {
	r    io.ReaderAt
	read int
}

func (c *countingAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.read += n
	return n, err
}

// sparseAt serves the listed header blocks and treats every other byte
// inside size as an unread body. A body read increments body.
type sparseAt struct {
	size   int64
	blocks []spanBlock
	read   int
	body   int
}

type spanBlock struct {
	off  int64
	data []byte
}

func (s *sparseAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= s.size {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= s.size {
			break
		}
		found := false
		for _, b := range s.blocks {
			if at >= b.off && at < b.off+int64(len(b.data)) {
				p[n] = b.data[at-b.off]
				found = true
				break
			}
		}
		if !found {
			p[n] = 0
			s.body++
		}
		n++
		s.read++
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func putBox(size uint32, tag string) []byte {
	b := make([]byte, 8)
	pio.PutU32BE(b[0:4], size)
	copy(b[4:8], tag)
	return b
}

func checkSpan(t *testing.T, got, want BoxSpan) {
	t.Helper()
	if got != want {
		t.Fatalf("span = %+v, want %+v", got, want)
	}
}

// TestScanBoxesSizeZero fails if a 32-bit size of 0 does not cover the
// bytes from the header through fileSize, or if the tail is read.
func TestScanBoxesSizeZero(t *testing.T) {
	t.Parallel()

	t.Run("whole file", func(t *testing.T) {
		t.Parallel()
		file := []byte{
			0x00, 0x00, 0x00, 0x00,
			'f', 'r', 'e', 'e',
			0x01, 0x02, 0x03, 0x04,
		}
		src := &countingAt{r: bytes.NewReader(file)}
		spans, err := ScanBoxes(src, int64(len(file)))
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 1 {
			t.Fatalf("len(spans) = %d, want 1", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       12,
			HeaderSize: 8,
			Tag:        freeTag,
			SizeIsEOF:  true,
		})
		if src.read != 8 {
			t.Fatalf("bytes read = %d, want 8", src.read)
		}
	})

	t.Run("after another box", func(t *testing.T) {
		t.Parallel()
		file := append(putBox(8, "ftyp"), []byte{
			0x00, 0x00, 0x00, 0x00,
			'm', 'd', 'a', 't',
			0xaa, 0xbb, 0xcc, 0xdd,
		}...)
		src := &countingAt{r: bytes.NewReader(file)}
		spans, err := ScanBoxes(src, int64(len(file)))
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 2 {
			t.Fatalf("len(spans) = %d, want 2", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       8,
			HeaderSize: 8,
			Tag:        Tag(0x66747970),
		})
		checkSpan(t, spans[1], BoxSpan{
			Offset:     8,
			Size:       12,
			HeaderSize: 8,
			Tag:        MDAT,
			SizeIsEOF:  true,
		})
		if src.read != 16 {
			t.Fatalf("bytes read = %d, want 16", src.read)
		}
	})
}

// TestScanBoxesLargeSize fails if a 32-bit size of 1 is not read as the
// following 64-bit length, or if the body is read.
func TestScanBoxesLargeSize(t *testing.T) {
	t.Parallel()

	header := []byte{
		0x00, 0x00, 0x00, 0x01,
		'm', 'd', 'a', 't',
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x14,
	}
	file := append(append([]byte{}, header...), 0x11, 0x22, 0x33, 0x44)
	src := &countingAt{r: bytes.NewReader(file)}

	spans, err := ScanBoxes(src, int64(len(file)))
	if err != nil {
		t.Fatalf("ScanBoxes: %v", err)
	}
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}
	checkSpan(t, spans[0], BoxSpan{
		Offset:     0,
		Size:       20,
		HeaderSize: 16,
		Tag:        MDAT,
	})
	if src.read != len(header) {
		t.Fatalf("bytes read = %d, want %d", src.read, len(header))
	}
}

// TestScanBoxesLargeSizePastEnd fails if a 64-bit length past the file
// is not marked truncated, or if the body is read.
func TestScanBoxesLargeSizePastEnd(t *testing.T) {
	t.Parallel()

	header := []byte{
		0x00, 0x00, 0x00, 0x01,
		'm', 'd', 'a', 't',
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x20,
	}
	src := &countingAt{r: bytes.NewReader(header)}
	spans, err := ScanBoxes(src, int64(len(header)))
	if err != nil {
		t.Fatalf("ScanBoxes: %v", err)
	}
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}
	checkSpan(t, spans[0], BoxSpan{
		Offset:     0,
		Size:       32,
		HeaderSize: 16,
		Tag:        MDAT,
		Truncated:  true,
	})
	if src.read != len(header) {
		t.Fatalf("bytes read = %d, want %d", src.read, len(header))
	}
}

// TestScanBoxesLargeSizeBelowHeader fails if a 64-bit length shorter
// than the 16-byte header is accepted as a box.
func TestScanBoxesLargeSizeBelowHeader(t *testing.T) {
	t.Parallel()

	file := []byte{
		0x00, 0x00, 0x00, 0x01,
		'm', 'd', 'a', 't',
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x08,
	}
	spans, err := ScanBoxes(bytes.NewReader(file), int64(len(file)))
	if err == nil {
		t.Fatal("ScanBoxes returned nil error for a largesize below 16")
	}
	const want = "mp4io: parse error: largesize:0"
	if err.Error() != want {
		t.Fatalf("ScanBoxes error = %q, want %q", err.Error(), want)
	}
	if len(spans) != 0 {
		t.Fatalf("len(spans) = %d, want 0", len(spans))
	}
}

// TestScanBoxesTruncatedMdat fails if a declared mdat size past the file
// returns an error, drops the span, or loads the bytes that remain.
func TestScanBoxesTruncatedMdat(t *testing.T) {
	t.Parallel()

	t.Run("lone box", func(t *testing.T) {
		t.Parallel()
		const declared = 6 * 1024 * 1024
		const fileSize = 20
		hdr := putBox(declared, "mdat")
		src := &sparseAt{size: fileSize, blocks: []spanBlock{{off: 0, data: hdr}}}

		spans, err := ScanBoxes(src, fileSize)
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 1 {
			t.Fatalf("len(spans) = %d, want 1", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       declared,
			HeaderSize: 8,
			Tag:        MDAT,
			Truncated:  true,
		})
		if src.body != 0 {
			t.Fatalf("body bytes read = %d, want 0", src.body)
		}
		if src.read != len(hdr) {
			t.Fatalf("bytes read = %d, want %d", src.read, len(hdr))
		}
	})

	t.Run("after a box", func(t *testing.T) {
		t.Parallel()
		const declared = 1000
		const fileSize = 20
		first := putBox(8, "free")
		second := putBox(declared, "mdat")
		src := &sparseAt{size: fileSize, blocks: []spanBlock{
			{off: 0, data: first},
			{off: 8, data: second},
		}}

		spans, err := ScanBoxes(src, fileSize)
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 2 {
			t.Fatalf("len(spans) = %d, want 2", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       8,
			HeaderSize: 8,
			Tag:        freeTag,
		})
		checkSpan(t, spans[1], BoxSpan{
			Offset:     8,
			Size:       declared,
			HeaderSize: 8,
			Tag:        MDAT,
			Truncated:  true,
		})
		if src.body != 0 || src.read != len(first)+len(second) {
			t.Fatalf("read = %d body = %d, want read %d and body 0", src.read, src.body, len(first)+len(second))
		}
	})
}

// TestScanBoxesShortHeader fails if a tail shorter than a header, or a
// largesize missing its 8 length bytes, returns an error instead of HeaderOnly.
func TestScanBoxesShortHeader(t *testing.T) {
	t.Parallel()

	t.Run("fewer than 8 bytes", func(t *testing.T) {
		t.Parallel()
		file := []byte{0x01, 0x02, 0x03, 0x04}
		spans, err := ScanBoxes(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 1 {
			t.Fatalf("len(spans) = %d, want 1", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       4,
			HeaderSize: 4,
			HeaderOnly: true,
		})
	})

	t.Run("tail after a box", func(t *testing.T) {
		t.Parallel()
		file := append(putBox(8, "free"), 0x01, 0x02, 0x03)
		spans, err := ScanBoxes(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 2 {
			t.Fatalf("len(spans) = %d, want 2", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       8,
			HeaderSize: 8,
			Tag:        freeTag,
		})
		checkSpan(t, spans[1], BoxSpan{
			Offset:     8,
			Size:       3,
			HeaderSize: 3,
			HeaderOnly: true,
		})
	})

	t.Run("largesize cut short", func(t *testing.T) {
		t.Parallel()
		file := []byte{
			0x00, 0x00, 0x00, 0x01,
			'm', 'd', 'a', 't',
			0x00, 0x00, 0x00, 0x14,
		}
		spans, err := ScanBoxes(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatalf("ScanBoxes: %v", err)
		}
		if len(spans) != 1 {
			t.Fatalf("len(spans) = %d, want 1", len(spans))
		}
		checkSpan(t, spans[0], BoxSpan{
			Offset:     0,
			Size:       12,
			HeaderSize: 8,
			Tag:        MDAT,
			HeaderOnly: true,
		})
	})
}

// TestScanBoxesMoovAfterLargeMdat fails if a moov that follows an mdat
// larger than 5 MiB is missed, or if that mdat body is read.
func TestScanBoxesMoovAfterLargeMdat(t *testing.T) {
	t.Parallel()

	const mdatSize = 6 * 1024 * 1024
	mdat := putBox(mdatSize, "mdat")
	moov := putBox(8, "moov")
	const fileSize = mdatSize + 8
	src := &sparseAt{size: fileSize, blocks: []spanBlock{
		{off: 0, data: mdat},
		{off: mdatSize, data: moov},
	}}

	spans, err := ScanBoxes(src, fileSize)
	if err != nil {
		t.Fatalf("ScanBoxes: %v", err)
	}
	if len(spans) != 2 {
		t.Fatalf("len(spans) = %d, want 2", len(spans))
	}
	checkSpan(t, spans[0], BoxSpan{
		Offset:     0,
		Size:       mdatSize,
		HeaderSize: 8,
		Tag:        MDAT,
	})
	checkSpan(t, spans[1], BoxSpan{
		Offset:     mdatSize,
		Size:       8,
		HeaderSize: 8,
		Tag:        MOOV,
	})
	if src.body != 0 {
		t.Fatalf("body bytes read = %d, want 0", src.body)
	}
	if src.read != len(mdat)+len(moov) {
		t.Fatalf("bytes read = %d, want %d", src.read, len(mdat)+len(moov))
	}
}

// TestScanBoxesReaderAtError fails if a read error drops spans already found
// or replaces the reader error.
func TestScanBoxesReaderAtError(t *testing.T) {
	t.Parallel()

	file := append(putBox(8, "free"), putBox(8, "mdat")...)
	src := failAt{inner: bytes.NewReader(file), at: 8}
	spans, err := ScanBoxes(src, int64(len(file)))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("ScanBoxes error = %v, want io.ErrUnexpectedEOF", err)
	}
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}
	checkSpan(t, spans[0], BoxSpan{
		Offset:     0,
		Size:       8,
		HeaderSize: 8,
		Tag:        freeTag,
	})
}

// failAt returns io.ErrUnexpectedEOF for a read at or past at.
type failAt struct {
	inner io.ReaderAt
	at    int64
}

func (f failAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.at {
		return 0, io.ErrUnexpectedEOF
	}
	return f.inner.ReadAt(p, off)
}

// TestScanBoxesSizeBelowHeader fails if a 32-bit size of 1..7 is treated
// as a box and the walk does not stop.
func TestScanBoxesSizeBelowHeader(t *testing.T) {
	t.Parallel()

	file := append(putBox(4, "free"), 0x00, 0x00, 0x00, 0x00)
	spans, err := ScanBoxes(bytes.NewReader(file), int64(len(file)))
	if err == nil {
		t.Fatal("ScanBoxes returned nil error for a 32-bit size below 8")
	}
	const want = "mp4io: parse error: len:0"
	if err.Error() != want {
		t.Fatalf("ScanBoxes error = %q, want %q", err.Error(), want)
	}
	if len(spans) != 0 {
		t.Fatalf("len(spans) = %d, want 0", len(spans))
	}
}
