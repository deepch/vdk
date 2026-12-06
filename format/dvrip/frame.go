package dvrip

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Frame markers. The media of a monitor stream is a byte sequence of
// frames, each starting with a big-endian 00 00 01 xx marker, split
// across monitor data messages regardless of frame boundaries.
const (
	frameInfo   = 0x1f9 // device info, skipped
	frameAudio  = 0x1fa
	frameVideoI = 0x1fc // key frame with stream parameters
	frameVideoP = 0x1fd
	frameJPEG   = 0x1fe // snapshot, skipped
)

// Media codes of video and audio frames.
const (
	mediaMPEG4 = 1
	mediaH264  = 2
	mediaH265  = 3
	mediaG711A = 0x0e
)

const (
	// maxFrameSize bounds one frame.
	maxFrameSize = 8 << 20
	// maxResync bounds the bytes skipped looking for a frame marker.
	maxResync = 1 << 20
)

var (
	ErrFrameTooLarge = errors.New("dvrip: frame too large")
	ErrNoFrameMarker = errors.New("dvrip: no frame marker in stream")
)

// frame is one media frame.
type frame struct {
	Kind  uint32
	Media byte

	// Video key frames only.
	FPS           int
	Width, Height int
	Time          time.Time

	// Audio only.
	SampleRate byte

	Data []byte
}

func (f *frame) isVideo() bool {
	return f.Kind == frameVideoI || f.Kind == frameVideoP
}

// frameReader splits a media byte stream into frames.
type frameReader struct {
	r *bufio.Reader
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{r: bufio.NewReaderSize(r, 64<<10)}
}

func validMarker(b []byte) bool {
	if b[0] != 0 || b[1] != 0 || b[2] != 1 {
		return false
	}
	switch 0x100 | uint32(b[3]) {
	case frameInfo, frameAudio, frameVideoI, frameVideoP, frameJPEG:
		return true
	}
	return false
}

// marker returns the next frame marker, skipping bytes that do not
// start one.
func (fr *frameReader) marker() (uint32, error) {
	for skipped := 0; skipped <= maxResync; skipped++ {
		b, err := fr.r.Peek(4)
		if err != nil {
			if err == io.EOF && len(b) > 0 {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		if validMarker(b) {
			fr.r.Discard(4)
			return binary.BigEndian.Uint32(b), nil
		}
		fr.r.Discard(1)
	}
	return 0, ErrNoFrameMarker
}

// next reads the next frame.
func (fr *frameReader) next() (f frame, err error) {
	if f.Kind, err = fr.marker(); err != nil {
		return
	}
	var size int
	switch f.Kind {
	case frameVideoI, frameJPEG:
		// media, fps, width/8, height/8, datetime, size
		var h [12]byte
		if err = fr.read(h[:]); err != nil {
			return
		}
		f.Media = h[0]
		f.FPS = int(h[1])
		f.Width, f.Height = int(h[2])*8, int(h[3])*8
		f.Time = parseDatetime(binary.LittleEndian.Uint32(h[4:]))
		size = int(binary.LittleEndian.Uint32(h[8:]))
	case frameVideoP:
		var h [4]byte
		if err = fr.read(h[:]); err != nil {
			return
		}
		size = int(binary.LittleEndian.Uint32(h[:]))
	case frameAudio, frameInfo:
		// media, sample rate, size
		var h [4]byte
		if err = fr.read(h[:]); err != nil {
			return
		}
		f.Media, f.SampleRate = h[0], h[1]
		size = int(binary.LittleEndian.Uint16(h[2:]))
	default:
		return f, fmt.Errorf("dvrip: unsupported frame type %#x", f.Kind)
	}
	if size > maxFrameSize {
		return f, ErrFrameTooLarge
	}
	f.Data = make([]byte, size)
	err = fr.read(f.Data)
	return
}

func (fr *frameReader) read(b []byte) error {
	_, err := io.ReadFull(fr.r, b)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// parseDatetime decodes the packed wall clock time of a key frame.
func parseDatetime(v uint32) time.Time {
	return time.Date(
		int(v>>26)+2000,
		time.Month((v>>22)&0x0f),
		int((v>>17)&0x1f),
		int((v>>12)&0x1f),
		int((v>>6)&0x3f),
		int(v&0x3f),
		0, time.UTC)
}
