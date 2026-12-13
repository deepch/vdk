package mp4io

import (
	"bytes"
	"io"
	"testing"

	"github.com/deepch/vdk/utils/bits/pio"
)

// TestReadFileAtomsRejectsOversizedBox fails if ReadFileAtoms stops
// returning parse error len:5242880 for a declared size above 5 MiB.
func TestReadFileAtomsRejectsOversizedBox(t *testing.T) {
	t.Parallel()

	const ceiling = 5242880
	hdr := make([]byte, 8)
	pio.PutU32BE(hdr[0:4], ceiling+1)
	copy(hdr[4:8], "free")

	_, err := ReadFileAtoms(bytes.NewReader(hdr))
	if err == nil {
		t.Fatal("ReadFileAtoms returned nil error for a box larger than 5242880")
	}
	const want = "mp4io: parse error: len:5242880"
	if err.Error() != want {
		t.Fatalf("ReadFileAtoms error = %q, want %q", err.Error(), want)
	}
}

// countingSeeker counts bytes read so a skipped body cannot hide in an allocation.
type countingSeeker struct {
	r    io.ReadSeeker
	read int
}

func (c *countingSeeker) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

func (c *countingSeeker) Seek(offset int64, whence int) (int64, error) {
	return c.r.Seek(offset, whence)
}

// TestReadAtomsSkipMdatDoesNotLoadLargeBody fails if ReadAtoms reads an mdat
// body, or rejects a declared size above 5 MiB, when SkipMdat is set and
// MaxBoxSize is 0.
func TestReadAtomsSkipMdatDoesNotLoadLargeBody(t *testing.T) {
	t.Parallel()

	const declared = 6 * 1024 * 1024
	hdr := make([]byte, 8)
	pio.PutU32BE(hdr[0:4], declared)
	copy(hdr[4:8], "mdat")
	src := &countingSeeker{r: bytes.NewReader(hdr)}

	atoms, err := ReadAtoms(src, AtomReadOptions{MaxBoxSize: 0, SkipMdat: true})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if len(atoms) != 1 {
		t.Fatalf("len(atoms) = %d, want 1", len(atoms))
	}
	box, ok := atoms[0].(*FileBox)
	if !ok {
		t.Fatalf("atom type = %T, want *FileBox", atoms[0])
	}
	if box.Tag() != MDAT {
		t.Fatalf("tag = %s, want mdat", box.Tag())
	}
	if box.DeclaredSize != declared {
		t.Fatalf("DeclaredSize = %d, want %d", box.DeclaredSize, declared)
	}
	_, gotSize := box.Pos()
	if gotSize != declared {
		t.Fatalf("Pos size = %d, want %d", gotSize, declared)
	}
	if len(box.Body) != 0 {
		t.Fatalf("mdat body length = %d, want 0", len(box.Body))
	}
	if src.read != len(hdr) {
		t.Fatalf("bytes read = %d, want %d", src.read, len(hdr))
	}
}

// TestReadAtomsLargeSizeHeaderRoundTrip fails if a size==1 header is rewritten
// as a 32-bit size or loses its largesize field.
func TestReadAtomsLargeSizeHeaderRoundTrip(t *testing.T) {
	t.Parallel()

	header := []byte{
		0x00, 0x00, 0x00, 0x01,
		'm', 'd', 'a', 't',
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x14,
	}
	body := []byte{0x11, 0x22, 0x33, 0x44}
	file := append(append([]byte{}, header...), body...)

	atoms, err := ReadAtoms(bytes.NewReader(file), AtomReadOptions{SkipMdat: true})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if len(atoms) != 1 {
		t.Fatalf("len(atoms) = %d, want 1", len(atoms))
	}
	box, ok := atoms[0].(*FileBox)
	if !ok {
		t.Fatalf("atom type = %T, want *FileBox", atoms[0])
	}
	if box.DeclaredSize != 20 {
		t.Fatalf("DeclaredSize = %d, want 20", box.DeclaredSize)
	}
	if len(box.Body) != 0 {
		t.Fatalf("mdat body length = %d, want 0", len(box.Body))
	}
	out := make([]byte, len(header))
	n := box.Marshal(out)
	if n != len(header) || !bytes.Equal(out[:n], header) {
		t.Fatalf("Marshal header = %x, want %x", out[:n], header)
	}
}

// TestReadAtomsSizeZeroRunsToParentEnd fails if a 32-bit size of 0 does not
// extend the box to the end of the ReadSeeker. A SectionReader stands in for
// a parent box; a bytes.Reader stands in for the file.
func TestReadAtomsSizeZeroRunsToParentEnd(t *testing.T) {
	t.Parallel()

	t.Run("file", func(t *testing.T) {
		t.Parallel()
		file := []byte{
			0x00, 0x00, 0x00, 0x00,
			'f', 'r', 'e', 'e',
			0x01, 0x02, 0x03, 0x04,
		}
		assertSizeZero(t, bytes.NewReader(file), 12)
	})

	t.Run("parent", func(t *testing.T) {
		t.Parallel()
		outer := bytes.Repeat([]byte{0xEE}, 50)
		copy(outer[10:], []byte{0x00, 0x00, 0x00, 0x00, 'm', 'd', 'a', 't'})
		parent := io.NewSectionReader(bytes.NewReader(outer), 10, 20)
		assertSizeZero(t, parent, 20)
	})
}

func assertSizeZero(t *testing.T, r io.ReadSeeker, wantSize uint64) {
	t.Helper()
	atoms, err := ReadAtoms(r, AtomReadOptions{SkipMdat: true})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if len(atoms) != 1 {
		t.Fatalf("len(atoms) = %d, want 1", len(atoms))
	}
	box, ok := atoms[0].(*FileBox)
	if !ok {
		t.Fatalf("atom type = %T, want *FileBox", atoms[0])
	}
	if box.DeclaredSize != wantSize {
		t.Fatalf("DeclaredSize = %d, want %d", box.DeclaredSize, wantSize)
	}
	if len(box.Header) < 4 || box.Header[0] != 0 || box.Header[1] != 0 || box.Header[2] != 0 || box.Header[3] != 0 {
		t.Fatalf("header = %x, want a 32-bit size of 0", box.Header)
	}
	if len(box.Body) != 0 {
		t.Fatalf("body length = %d, want 0", len(box.Body))
	}
}

// TestReadAtomsParsesMoovBeforeLargeMdat fails if a normal moov is not
// unmarshaled, or if a following mdat larger than 5 MiB is loaded or rejected
// when SkipMdat is set.
func TestReadAtomsParsesMoovBeforeLargeMdat(t *testing.T) {
	t.Parallel()

	const declared = 6 * 1024 * 1024
	file := make([]byte, 16)
	pio.PutU32BE(file[0:4], 8)
	copy(file[4:8], "moov")
	pio.PutU32BE(file[8:12], declared)
	copy(file[12:16], "mdat")
	src := &countingSeeker{r: bytes.NewReader(file)}

	atoms, err := ReadAtoms(src, AtomReadOptions{MaxBoxSize: 0, SkipMdat: true})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if len(atoms) != 2 {
		t.Fatalf("len(atoms) = %d, want 2", len(atoms))
	}
	if _, ok := atoms[0].(*Movie); !ok {
		t.Fatalf("first atom type = %T, want *Movie", atoms[0])
	}
	box, ok := atoms[1].(*FileBox)
	if !ok {
		t.Fatalf("second atom type = %T, want *FileBox", atoms[1])
	}
	if box.DeclaredSize != declared || len(box.Body) != 0 {
		t.Fatalf("mdat size=%d body=%d, want size %d and empty body", box.DeclaredSize, len(box.Body), declared)
	}
	if src.read != len(file) {
		t.Fatalf("bytes read = %d, want %d", src.read, len(file))
	}
}

// TestReadAtomsStartsAtCurrentOffset fails if ReadAtoms rewinds and returns
// boxes that sit before the caller's current offset.
func TestReadAtomsStartsAtCurrentOffset(t *testing.T) {
	t.Parallel()

	file := []byte{
		0x00, 0x00, 0x00, 0x08, 'f', 'r', 'e', 'e',
		0x00, 0x00, 0x00, 0x08, 'm', 'd', 'a', 't',
	}
	r := bytes.NewReader(file)
	if _, err := r.Seek(8, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	atoms, err := ReadAtoms(r, AtomReadOptions{SkipMdat: true})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if len(atoms) != 1 {
		t.Fatalf("len(atoms) = %d, want 1", len(atoms))
	}
	if atoms[0].Tag() != MDAT {
		t.Fatalf("tag = %s, want mdat", atoms[0].Tag())
	}
	gotOff, _ := atoms[0].Pos()
	if gotOff != 8 {
		t.Fatalf("offset = %d, want 8", gotOff)
	}
}

// TestReadAtomsMaxBoxSizeRejectsDeclaredSize fails if a positive MaxBoxSize
// does not reject a larger declared size.
func TestReadAtomsMaxBoxSizeRejectsDeclaredSize(t *testing.T) {
	t.Parallel()

	hdr := make([]byte, 8)
	pio.PutU32BE(hdr[0:4], 32)
	copy(hdr[4:8], "free")

	_, err := ReadAtoms(bytes.NewReader(hdr), AtomReadOptions{MaxBoxSize: 16})
	if err == nil {
		t.Fatal("ReadAtoms returned nil error for a box larger than MaxBoxSize")
	}
	const want = "mp4io: parse error: len:16"
	if err.Error() != want {
		t.Fatalf("ReadAtoms error = %q, want %q", err.Error(), want)
	}
}

// TestReadAtomsReadsMdatBodyWhenAsked fails if SkipMdat false drops the body.
func TestReadAtomsReadsMdatBodyWhenAsked(t *testing.T) {
	t.Parallel()

	file := []byte{
		0x00, 0x00, 0x00, 0x0c,
		'm', 'd', 'a', 't',
		0xaa, 0xbb, 0xcc, 0xdd,
	}
	atoms, err := ReadAtoms(bytes.NewReader(file), AtomReadOptions{})
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	box, ok := atoms[0].(*FileBox)
	if !ok {
		t.Fatalf("atom type = %T, want *FileBox", atoms[0])
	}
	want := []byte{0xaa, 0xbb, 0xcc, 0xdd}
	if !bytes.Equal(box.Body, want) {
		t.Fatalf("body = %x, want %x", box.Body, want)
	}
	out := make([]byte, len(file))
	n := box.Marshal(out)
	if n != len(file) || !bytes.Equal(out[:n], file) {
		t.Fatalf("Marshal = %x, want %x", out[:n], file)
	}
}
