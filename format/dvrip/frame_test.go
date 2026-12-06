package dvrip

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/rand"
	"testing"
	"testing/iotest"
	"time"
)

// Frame builders in the device's wire format.

func annexB(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = append(b, 0, 0, 0, 1)
		b = append(b, n...)
	}
	return b
}

func iFrame(media byte, fps byte, data []byte) []byte {
	b := []byte{0, 0, 1, 0xfc, media, fps, 1920 / 8, 1080 / 8}
	b = binary.LittleEndian.AppendUint32(b, packDatetime(time.Date(2026, 12, 6, 13, 14, 15, 0, time.UTC)))
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func pFrame(data []byte) []byte {
	b := binary.LittleEndian.AppendUint32([]byte{0, 0, 1, 0xfd}, uint32(len(data)))
	return append(b, data...)
}

func audioFrame(media byte, data []byte) []byte {
	b := binary.LittleEndian.AppendUint16([]byte{0, 0, 1, 0xfa, media, 2}, uint16(len(data)))
	return append(b, data...)
}

func infoFrame(data []byte) []byte {
	b := binary.LittleEndian.AppendUint16([]byte{0, 0, 1, 0xf9, 1, 0}, uint16(len(data)))
	return append(b, data...)
}

func packDatetime(t time.Time) uint32 {
	return uint32(t.Year()-2000)<<26 | uint32(t.Month())<<22 | uint32(t.Day())<<17 |
		uint32(t.Hour())<<12 | uint32(t.Minute())<<6 | uint32(t.Second())
}

func TestParseDatetime(t *testing.T) {
	want := time.Date(2026, 12, 6, 13, 14, 15, 0, time.UTC)
	if got := parseDatetime(packDatetime(want)); !got.Equal(want) {
		t.Errorf("parseDatetime = %v, want %v", got, want)
	}
}

func TestFrameReader(t *testing.T) {
	idr := annexB(testSPS, testPPS, []byte{0x65, 1, 2, 3})
	var stream []byte
	stream = append(stream, 0xde, 0xad, 0, 0, 1) // garbage before the first marker
	stream = append(stream, iFrame(mediaH264, 25, idr)...)
	stream = append(stream, infoFrame([]byte("info"))...)
	stream = append(stream, audioFrame(mediaG711A, make([]byte, 320))...)
	stream = append(stream, pFrame(annexB([]byte{0x41, 9}))...)

	// One byte at a time: frames span any number of messages.
	fr := newFrameReader(iotest.OneByteReader(bytes.NewReader(stream)))

	f, err := fr.next()
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != frameVideoI || f.Media != mediaH264 || f.FPS != 25 || f.Width != 1920 || f.Height != 1080 ||
		!bytes.Equal(f.Data, idr) || f.Time.Year() != 2026 {
		t.Fatalf("I frame = %+v", f)
	}
	if f, err = fr.next(); err != nil || f.Kind != frameInfo || string(f.Data) != "info" {
		t.Fatalf("info frame = %+v, %v", f, err)
	}
	if f, err = fr.next(); err != nil || f.Kind != frameAudio || f.Media != mediaG711A || len(f.Data) != 320 {
		t.Fatalf("audio frame = %+v, %v", f, err)
	}
	if f, err = fr.next(); err != nil || f.Kind != frameVideoP || len(f.Data) != 6 {
		t.Fatalf("P frame = %+v, %v", f, err)
	}
	if _, err = fr.next(); err != io.EOF {
		t.Fatalf("end: err = %v", err)
	}
}

func TestFrameReaderErrors(t *testing.T) {
	big := binary.LittleEndian.AppendUint32([]byte{0, 0, 1, 0xfd}, maxFrameSize+1)
	if _, err := newFrameReader(bytes.NewReader(big)).next(); err != ErrFrameTooLarge {
		t.Errorf("large frame: err = %v", err)
	}
	short := pFrame([]byte{1, 2, 3})
	if _, err := newFrameReader(bytes.NewReader(short[:len(short)-1])).next(); err != io.ErrUnexpectedEOF {
		t.Errorf("short frame: err = %v", err)
	}
	if _, err := newFrameReader(bytes.NewReader(make([]byte, maxResync+8))).next(); err != ErrNoFrameMarker {
		t.Errorf("no marker: err = %v", err)
	}
}

// Random input must end in an error, never a panic.
func TestMalformedStreamDoesNotPanic(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 200; i++ {
		var stream []byte
		for j := 0; j < 20; j++ {
			junk := make([]byte, rnd.Intn(64))
			rnd.Read(junk)
			switch rnd.Intn(4) {
			case 0:
				stream = append(stream, iFrame(byte(rnd.Intn(4)), byte(rnd.Intn(30)), append([]byte{0, 0, 1}, junk...))...)
			case 1:
				stream = append(stream, pFrame(append([]byte{0, 0, 1}, junk...))...)
			case 2:
				stream = append(stream, audioFrame(mediaG711A, junk)...)
			default:
				stream = append(stream, junk...)
			}
		}
		fr := newFrameReader(bytes.NewReader(stream))
		d := demuxer{}
		for {
			f, err := fr.next()
			if err != nil {
				break
			}
			d.handle(&f)
		}
	}
}
