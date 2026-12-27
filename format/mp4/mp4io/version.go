package mp4io

import (
	"time"

	"github.com/deepch/vdk/utils/bits/pio"
)

// MovieHeaderFields is an mvhd box.
// Duration is an unsigned count of TimeScale units.
type MovieHeaderFields struct {
	Version           uint8
	Flags             uint32
	CreateTime        time.Time
	ModifyTime        time.Time
	TimeScale         uint32
	Duration          uint64
	PreferredRate     float64
	PreferredVolume   float64
	Matrix            [9]int32
	PreviewTime       time.Time
	PreviewDuration   time.Time
	PosterTime        time.Time
	SelectionTime     time.Time
	SelectionDuration time.Time
	CurrentTime       time.Time
	NextTrackId       uint32
}

// TrackHeaderFields is a tkhd box.
// Duration is an unsigned count of the media timescale units.
type TrackHeaderFields struct {
	Version        uint8
	Flags          uint32
	CreateTime     time.Time
	ModifyTime     time.Time
	TrackId        uint32
	Duration       uint64
	Layer          int16
	AlternateGroup int16
	Volume         float64
	Matrix         [9]int32
	TrackWidth     float64
	TrackHeight    float64
}

// MediaHeaderFields is an mdhd box.
// Duration is an unsigned count of TimeScale units.
type MediaHeaderFields struct {
	Version    uint8
	Flags      uint32
	CreateTime time.Time
	ModifyTime time.Time
	TimeScale  uint32
	Duration   uint64
	Language   int16
	Quality    int16
}

// ParseMovieHeader reads an mvhd box from b.
// b includes the 8-byte size and type. n is how many bytes were consumed.
// Version 0 stores creation, modification, and duration in 32 bits.
// Version 1 stores those three values in 64 bits.
// A version other than 0 or 1, or a buffer shorter than the fields for
// that version, returns an error.
func ParseMovieHeader(b []byte, offset int) (MovieHeaderFields, int, error) {
	var h MovieHeaderFields
	version, flags, n, err := readHeaderVersion(b, offset)
	if err != nil {
		return h, n, err
	}
	h.Version = version
	h.Flags = flags
	wide := version == 1
	h.CreateTime, n, err = readHeaderTime(b, n, offset, wide, "CreateTime")
	if err != nil {
		return h, n, err
	}
	h.ModifyTime, n, err = readHeaderTime(b, n, offset, wide, "ModifyTime")
	if err != nil {
		return h, n, err
	}
	h.TimeScale, n, err = readU32Field(b, n, offset, "TimeScale")
	if err != nil {
		return h, n, err
	}
	h.Duration, n, err = readHeaderDuration(b, n, offset, wide)
	if err != nil {
		return h, n, err
	}
	if err = needHeaderBytes(b, n, 4, offset, "PreferredRate"); err != nil {
		return h, n, err
	}
	h.PreferredRate = GetFixed32(b[n:])
	n += 4
	if err = needHeaderBytes(b, n, 2, offset, "PreferredVolume"); err != nil {
		return h, n, err
	}
	h.PreferredVolume = GetFixed16(b[n:])
	n += 2
	n, err = skipHeaderBytes(b, n, 10, offset, "Matrix")
	if err != nil {
		return h, n, err
	}
	h.Matrix, n, err = readHeaderMatrix(b, n, offset)
	if err != nil {
		return h, n, err
	}
	h.PreviewTime, n, err = readHeaderTime(b, n, offset, false, "PreviewTime")
	if err != nil {
		return h, n, err
	}
	h.PreviewDuration, n, err = readHeaderTime(b, n, offset, false, "PreviewDuration")
	if err != nil {
		return h, n, err
	}
	h.PosterTime, n, err = readHeaderTime(b, n, offset, false, "PosterTime")
	if err != nil {
		return h, n, err
	}
	h.SelectionTime, n, err = readHeaderTime(b, n, offset, false, "SelectionTime")
	if err != nil {
		return h, n, err
	}
	h.SelectionDuration, n, err = readHeaderTime(b, n, offset, false, "SelectionDuration")
	if err != nil {
		return h, n, err
	}
	h.CurrentTime, n, err = readHeaderTime(b, n, offset, false, "CurrentTime")
	if err != nil {
		return h, n, err
	}
	h.NextTrackId, n, err = readU32Field(b, n, offset, "NextTrackId")
	if err != nil {
		return h, n, err
	}
	return h, n, nil
}

// ParseTrackHeader reads a tkhd box from b.
// b includes the 8-byte size and type. n is how many bytes were consumed.
// Version 0 stores creation, modification, and duration in 32 bits.
// Version 1 stores those three values in 64 bits.
// A version other than 0 or 1, or a buffer shorter than the fields for
// that version, returns an error.
func ParseTrackHeader(b []byte, offset int) (TrackHeaderFields, int, error) {
	var h TrackHeaderFields
	version, flags, n, err := readHeaderVersion(b, offset)
	if err != nil {
		return h, n, err
	}
	h.Version = version
	h.Flags = flags
	wide := version == 1
	h.CreateTime, n, err = readHeaderTime(b, n, offset, wide, "CreateTime")
	if err != nil {
		return h, n, err
	}
	h.ModifyTime, n, err = readHeaderTime(b, n, offset, wide, "ModifyTime")
	if err != nil {
		return h, n, err
	}
	h.TrackId, n, err = readU32Field(b, n, offset, "TrackId")
	if err != nil {
		return h, n, err
	}
	n, err = skipHeaderBytes(b, n, 4, offset, "Duration")
	if err != nil {
		return h, n, err
	}
	h.Duration, n, err = readHeaderDuration(b, n, offset, wide)
	if err != nil {
		return h, n, err
	}
	n, err = skipHeaderBytes(b, n, 8, offset, "Layer")
	if err != nil {
		return h, n, err
	}
	h.Layer, n, err = readI16Field(b, n, offset, "Layer")
	if err != nil {
		return h, n, err
	}
	h.AlternateGroup, n, err = readI16Field(b, n, offset, "AlternateGroup")
	if err != nil {
		return h, n, err
	}
	if err = needHeaderBytes(b, n, 2, offset, "Volume"); err != nil {
		return h, n, err
	}
	h.Volume = GetFixed16(b[n:])
	n += 2
	n, err = skipHeaderBytes(b, n, 2, offset, "Matrix")
	if err != nil {
		return h, n, err
	}
	h.Matrix, n, err = readHeaderMatrix(b, n, offset)
	if err != nil {
		return h, n, err
	}
	if err = needHeaderBytes(b, n, 4, offset, "TrackWidth"); err != nil {
		return h, n, err
	}
	h.TrackWidth = GetFixed32(b[n:])
	n += 4
	if err = needHeaderBytes(b, n, 4, offset, "TrackHeight"); err != nil {
		return h, n, err
	}
	h.TrackHeight = GetFixed32(b[n:])
	n += 4
	return h, n, nil
}

// ParseMediaHeader reads an mdhd box from b.
// b includes the 8-byte size and type. n is how many bytes were consumed.
// Version 0 stores creation, modification, and duration in 32 bits.
// Version 1 stores those three values in 64 bits.
// A version other than 0 or 1, or a buffer shorter than the fields for
// that version, returns an error.
func ParseMediaHeader(b []byte, offset int) (MediaHeaderFields, int, error) {
	var h MediaHeaderFields
	version, flags, n, err := readHeaderVersion(b, offset)
	if err != nil {
		return h, n, err
	}
	h.Version = version
	h.Flags = flags
	wide := version == 1
	h.CreateTime, n, err = readHeaderTime(b, n, offset, wide, "CreateTime")
	if err != nil {
		return h, n, err
	}
	h.ModifyTime, n, err = readHeaderTime(b, n, offset, wide, "ModifyTime")
	if err != nil {
		return h, n, err
	}
	h.TimeScale, n, err = readU32Field(b, n, offset, "TimeScale")
	if err != nil {
		return h, n, err
	}
	h.Duration, n, err = readHeaderDuration(b, n, offset, wide)
	if err != nil {
		return h, n, err
	}
	h.Language, n, err = readI16Field(b, n, offset, "Language")
	if err != nil {
		return h, n, err
	}
	h.Quality, n, err = readI16Field(b, n, offset, "Quality")
	if err != nil {
		return h, n, err
	}
	return h, n, nil
}

func readHeaderVersion(b []byte, offset int) (version uint8, flags uint32, n int, err error) {
	n = 8
	if err = needHeaderBytes(b, n, 1, offset, "Version"); err != nil {
		return
	}
	version = pio.U8(b[n:])
	if version > 1 {
		err = parseErr("Version", offset+8, nil)
		return
	}
	n++
	if err = needHeaderBytes(b, n, 3, offset, "Flags"); err != nil {
		return
	}
	flags = pio.U24BE(b[n:])
	n += 3
	return
}

func readHeaderTime(b []byte, n, offset int, wide bool, field string) (time.Time, int, error) {
	size := 4
	if wide {
		size = 8
	}
	if err := needHeaderBytes(b, n, size, offset, field); err != nil {
		return time.Time{}, n, err
	}
	if wide {
		return GetTime64(b[n:]), n + size, nil
	}
	return GetTime32(b[n:]), n + size, nil
}

func readHeaderDuration(b []byte, n, offset int, wide bool) (uint64, int, error) {
	size := 4
	if wide {
		size = 8
	}
	if err := needHeaderBytes(b, n, size, offset, "Duration"); err != nil {
		return 0, n, err
	}
	if wide {
		return pio.U64BE(b[n:]), n + size, nil
	}
	return uint64(pio.U32BE(b[n:])), n + size, nil
}

func readU32Field(b []byte, n, offset int, field string) (uint32, int, error) {
	if err := needHeaderBytes(b, n, 4, offset, field); err != nil {
		return 0, n, err
	}
	return pio.U32BE(b[n:]), n + 4, nil
}

func readI16Field(b []byte, n, offset int, field string) (int16, int, error) {
	if err := needHeaderBytes(b, n, 2, offset, field); err != nil {
		return 0, n, err
	}
	return pio.I16BE(b[n:]), n + 2, nil
}

func readHeaderMatrix(b []byte, n, offset int) ([9]int32, int, error) {
	var matrix [9]int32
	if err := needHeaderBytes(b, n, 4*len(matrix), offset, "Matrix"); err != nil {
		return matrix, n, err
	}
	for i := range matrix {
		matrix[i] = pio.I32BE(b[n:])
		n += 4
	}
	return matrix, n, nil
}

func skipHeaderBytes(b []byte, n, size, offset int, field string) (int, error) {
	if err := needHeaderBytes(b, n, size, offset, field); err != nil {
		return n, err
	}
	return n + size, nil
}

func needHeaderBytes(b []byte, n, size, offset int, field string) error {
	if n < 0 || size < 0 || n > len(b) || size > len(b)-n {
		return parseErr(field, n+offset, nil)
	}
	return nil
}
