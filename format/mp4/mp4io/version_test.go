package mp4io

import (
	"testing"
	"time"

	"github.com/deepch/vdk/utils/bits/pio"
)

func mp4Time(sec uint64) time.Time {
	epoch := time.Date(1904, time.January, 1, 0, 0, 0, 0, time.UTC)
	return epoch.Add(time.Duration(sec) * time.Second)
}

// TestParseMovieHeader fails if a version 0 mvhd disagrees with Marshal,
// if a version 1 mvhd drops the high half of a 64-bit time or duration,
// or if a buffer shorter than that version's fields is accepted.
func TestParseMovieHeader(t *testing.T) {
	t.Parallel()

	t.Run("version 0", func(t *testing.T) {
		t.Parallel()
		raw, want := movieHeaderV0()
		if len(raw) != 108 {
			t.Fatalf("version 0 mvhd length = %d, want 108", len(raw))
		}
		if pio.U8(raw[8:]) != 0 || pio.U32BE(raw[20:]) != want.TimeScale || pio.U32BE(raw[24:]) != uint32(want.Duration) {
			t.Fatalf("version 0 layout version=%d scale=%d duration=%d", pio.U8(raw[8:]), pio.U32BE(raw[20:]), pio.U32BE(raw[24:]))
		}
		got, n, err := ParseMovieHeader(raw, 20)
		if err != nil {
			t.Fatalf("ParseMovieHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertMovieHeader(t, got, want)
	})

	t.Run("version 1", func(t *testing.T) {
		t.Parallel()
		raw, want := movieHeaderV1()
		if len(raw) != 120 {
			t.Fatalf("version 1 mvhd length = %d, want 120", len(raw))
		}
		if pio.U8(raw[8:]) != 1 || pio.U64BE(raw[12:]) != 0x100000002 || pio.U64BE(raw[32:]) != 0x100000001 {
			t.Fatalf("version 1 layout version=%d create=%#x duration=%#x", pio.U8(raw[8:]), pio.U64BE(raw[12:]), pio.U64BE(raw[32:]))
		}
		got, n, err := ParseMovieHeader(raw, 0)
		if err != nil {
			t.Fatalf("ParseMovieHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertMovieHeader(t, got, want)
	})

	t.Run("short header", func(t *testing.T) {
		t.Parallel()
		raw, _ := movieHeaderV1()
		for _, n := range []int{0, 7, 8, 11, 16, 108, len(raw) - 1} {
			if _, _, err := ParseMovieHeader(raw[:n], 0); err == nil {
				t.Fatalf("ParseMovieHeader accepted %d bytes of a %d byte version 1 mvhd", n, len(raw))
			}
		}
		bad := append([]byte(nil), raw...)
		bad[8] = 2
		if _, _, err := ParseMovieHeader(bad, 0); err == nil {
			t.Fatal("ParseMovieHeader accepted version 2")
		}
	})
}

// TestParseTrackHeader fails if a version 0 tkhd disagrees with Marshal,
// if a version 1 tkhd drops the high half of a 64-bit duration,
// or if a buffer shorter than that version's fields is accepted.
func TestParseTrackHeader(t *testing.T) {
	t.Parallel()

	t.Run("version 0", func(t *testing.T) {
		t.Parallel()
		raw, want := trackHeaderV0()
		if len(raw) != 92 {
			t.Fatalf("version 0 tkhd length = %d, want 92", len(raw))
		}
		if pio.U8(raw[8:]) != 0 || pio.U32BE(raw[20:]) != want.TrackId || pio.U32BE(raw[28:]) != uint32(want.Duration) {
			t.Fatalf("version 0 layout version=%d id=%d duration=%d", pio.U8(raw[8:]), pio.U32BE(raw[20:]), pio.U32BE(raw[28:]))
		}
		got, n, err := ParseTrackHeader(raw, 4)
		if err != nil {
			t.Fatalf("ParseTrackHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertTrackHeader(t, got, want)
	})

	t.Run("version 1", func(t *testing.T) {
		t.Parallel()
		raw, want := trackHeaderV1()
		if len(raw) != 104 {
			t.Fatalf("version 1 tkhd length = %d, want 104", len(raw))
		}
		if pio.U8(raw[8:]) != 1 || pio.U64BE(raw[12:]) != 0x100000002 || pio.U64BE(raw[36:]) != 0x100000001 {
			t.Fatalf("version 1 layout version=%d create=%#x duration=%#x", pio.U8(raw[8:]), pio.U64BE(raw[12:]), pio.U64BE(raw[36:]))
		}
		got, n, err := ParseTrackHeader(raw, 0)
		if err != nil {
			t.Fatalf("ParseTrackHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertTrackHeader(t, got, want)
	})

	t.Run("short header", func(t *testing.T) {
		t.Parallel()
		raw, _ := trackHeaderV1()
		for _, n := range []int{0, 7, 16, 92, len(raw) - 1} {
			if _, _, err := ParseTrackHeader(raw[:n], 0); err == nil {
				t.Fatalf("ParseTrackHeader accepted %d bytes of a %d byte version 1 tkhd", n, len(raw))
			}
		}
	})
}

// TestParseMediaHeader fails if a version 0 mdhd disagrees with Marshal,
// if a version 1 mdhd drops the high half of a 64-bit duration,
// or if a buffer shorter than that version's fields is accepted.
func TestParseMediaHeader(t *testing.T) {
	t.Parallel()

	t.Run("version 0", func(t *testing.T) {
		t.Parallel()
		raw, want := mediaHeaderV0()
		if len(raw) != 32 {
			t.Fatalf("version 0 mdhd length = %d, want 32", len(raw))
		}
		if pio.U8(raw[8:]) != 0 || pio.U32BE(raw[20:]) != want.TimeScale || pio.U32BE(raw[24:]) != uint32(want.Duration) {
			t.Fatalf("version 0 layout version=%d scale=%d duration=%d", pio.U8(raw[8:]), pio.U32BE(raw[20:]), pio.U32BE(raw[24:]))
		}
		got, n, err := ParseMediaHeader(raw, 8)
		if err != nil {
			t.Fatalf("ParseMediaHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertMediaHeader(t, got, want)
	})

	t.Run("version 1", func(t *testing.T) {
		t.Parallel()
		raw, want := mediaHeaderV1()
		if len(raw) != 44 {
			t.Fatalf("version 1 mdhd length = %d, want 44", len(raw))
		}
		if pio.U8(raw[8:]) != 1 || pio.U64BE(raw[12:]) != 0x100000002 || pio.U64BE(raw[32:]) != 0x100000001 {
			t.Fatalf("version 1 layout version=%d create=%#x duration=%#x", pio.U8(raw[8:]), pio.U64BE(raw[12:]), pio.U64BE(raw[32:]))
		}
		got, n, err := ParseMediaHeader(raw, 0)
		if err != nil {
			t.Fatalf("ParseMediaHeader: %v", err)
		}
		if n != len(raw) {
			t.Fatalf("n = %d, want %d", n, len(raw))
		}
		assertMediaHeader(t, got, want)
	})

	t.Run("short header", func(t *testing.T) {
		t.Parallel()
		raw, _ := mediaHeaderV1()
		for _, n := range []int{0, 7, 16, 32, len(raw) - 1} {
			if _, _, err := ParseMediaHeader(raw[:n], 0); err == nil {
				t.Fatalf("ParseMediaHeader accepted %d bytes of a %d byte version 1 mdhd", n, len(raw))
			}
		}
	})
}

func movieHeaderV0() ([]byte, MovieHeaderFields) {
	matrix := headerMatrix()
	h := MovieHeader{
		Version:           0,
		Flags:             0x010203,
		CreateTime:        mp4Time(1000),
		ModifyTime:        mp4Time(2000),
		TimeScale:         1000,
		Duration:          48000,
		PreferredRate:     1.5,
		PreferredVolume:   0.5,
		Matrix:            matrix,
		PreviewTime:       mp4Time(10),
		PreviewDuration:   mp4Time(11),
		PosterTime:        mp4Time(12),
		SelectionTime:     mp4Time(13),
		SelectionDuration: mp4Time(14),
		CurrentTime:       mp4Time(15),
		NextTrackId:       4,
	}
	raw := make([]byte, h.Len())
	h.Marshal(raw)
	return raw, MovieHeaderFields{
		Version:           0,
		Flags:             0x010203,
		CreateTime:        h.CreateTime,
		ModifyTime:        h.ModifyTime,
		TimeScale:         1000,
		Duration:          48000,
		PreferredRate:     1.5,
		PreferredVolume:   0.5,
		Matrix:            matrix,
		PreviewTime:       h.PreviewTime,
		PreviewDuration:   h.PreviewDuration,
		PosterTime:        h.PosterTime,
		SelectionTime:     h.SelectionTime,
		SelectionDuration: h.SelectionDuration,
		CurrentTime:       h.CurrentTime,
		NextTrackId:       4,
	}
}

func movieHeaderV1() ([]byte, MovieHeaderFields) {
	const (
		create = 0x100000002
		modify = 0x100000003
		scale  = 90000
		dur    = 0x100000001
	)
	matrix := headerMatrix()
	raw := make([]byte, 120)
	pio.PutU32BE(raw[0:], uint32(len(raw)))
	pio.PutU32BE(raw[4:], uint32(MVHD))
	raw[8] = 1
	pio.PutU24BE(raw[9:], 0x010203)
	pio.PutU64BE(raw[12:], create)
	pio.PutU64BE(raw[20:], modify)
	pio.PutU32BE(raw[28:], scale)
	pio.PutU64BE(raw[32:], dur)
	PutFixed32(raw[40:], 1.5)
	PutFixed16(raw[44:], 0.5)
	putMatrix(raw[56:], matrix)
	pio.PutU32BE(raw[92:], 10)
	pio.PutU32BE(raw[96:], 11)
	pio.PutU32BE(raw[100:], 12)
	pio.PutU32BE(raw[104:], 13)
	pio.PutU32BE(raw[108:], 14)
	pio.PutU32BE(raw[112:], 15)
	pio.PutU32BE(raw[116:], 4)
	return raw, MovieHeaderFields{
		Version:           1,
		Flags:             0x010203,
		CreateTime:        mp4Time(create),
		ModifyTime:        mp4Time(modify),
		TimeScale:         scale,
		Duration:          dur,
		PreferredRate:     1.5,
		PreferredVolume:   0.5,
		Matrix:            matrix,
		PreviewTime:       mp4Time(10),
		PreviewDuration:   mp4Time(11),
		PosterTime:        mp4Time(12),
		SelectionTime:     mp4Time(13),
		SelectionDuration: mp4Time(14),
		CurrentTime:       mp4Time(15),
		NextTrackId:       4,
	}
}

func trackHeaderV0() ([]byte, TrackHeaderFields) {
	matrix := headerMatrix()
	h := TrackHeader{
		Version:        0,
		Flags:          0x7,
		CreateTime:     mp4Time(1000),
		ModifyTime:     mp4Time(2000),
		TrackId:        7,
		Duration:       48000,
		Layer:          -1,
		AlternateGroup: 2,
		Volume:         1,
		Matrix:         matrix,
		TrackWidth:     320,
		TrackHeight:    240,
	}
	raw := make([]byte, h.Len())
	h.Marshal(raw)
	return raw, TrackHeaderFields{
		Version:        0,
		Flags:          0x7,
		CreateTime:     h.CreateTime,
		ModifyTime:     h.ModifyTime,
		TrackId:        7,
		Duration:       48000,
		Layer:          -1,
		AlternateGroup: 2,
		Volume:         1,
		Matrix:         matrix,
		TrackWidth:     320,
		TrackHeight:    240,
	}
}

func trackHeaderV1() ([]byte, TrackHeaderFields) {
	const (
		create = 0x100000002
		modify = 0x100000003
		dur    = 0x100000001
	)
	matrix := headerMatrix()
	raw := make([]byte, 104)
	pio.PutU32BE(raw[0:], uint32(len(raw)))
	pio.PutU32BE(raw[4:], uint32(TKHD))
	raw[8] = 1
	pio.PutU24BE(raw[9:], 0x7)
	pio.PutU64BE(raw[12:], create)
	pio.PutU64BE(raw[20:], modify)
	pio.PutU32BE(raw[28:], 7)
	pio.PutU64BE(raw[36:], dur)
	pio.PutI16BE(raw[52:], -1)
	pio.PutI16BE(raw[54:], 2)
	PutFixed16(raw[56:], 1)
	putMatrix(raw[60:], matrix)
	PutFixed32(raw[96:], 1920)
	PutFixed32(raw[100:], 1080)
	return raw, TrackHeaderFields{
		Version:        1,
		Flags:          0x7,
		CreateTime:     mp4Time(create),
		ModifyTime:     mp4Time(modify),
		TrackId:        7,
		Duration:       dur,
		Layer:          -1,
		AlternateGroup: 2,
		Volume:         1,
		Matrix:         matrix,
		TrackWidth:     1920,
		TrackHeight:    1080,
	}
}

func mediaHeaderV0() ([]byte, MediaHeaderFields) {
	h := MediaHeader{
		Version:    0,
		Flags:      0x010203,
		CreateTime: mp4Time(1000),
		ModifyTime: mp4Time(2000),
		TimeScale:  8000,
		Duration:   16000,
		Language:   0x55c4,
		Quality:    0,
	}
	raw := make([]byte, h.Len())
	h.Marshal(raw)
	return raw, MediaHeaderFields{
		Version:    0,
		Flags:      0x010203,
		CreateTime: h.CreateTime,
		ModifyTime: h.ModifyTime,
		TimeScale:  8000,
		Duration:   16000,
		Language:   0x55c4,
		Quality:    0,
	}
}

func mediaHeaderV1() ([]byte, MediaHeaderFields) {
	const (
		create = 0x100000002
		modify = 0x100000003
		dur    = 0x100000001
	)
	raw := make([]byte, 44)
	pio.PutU32BE(raw[0:], uint32(len(raw)))
	pio.PutU32BE(raw[4:], uint32(MDHD))
	raw[8] = 1
	pio.PutU24BE(raw[9:], 0x010203)
	pio.PutU64BE(raw[12:], create)
	pio.PutU64BE(raw[20:], modify)
	pio.PutU32BE(raw[28:], 48000)
	pio.PutU64BE(raw[32:], dur)
	pio.PutI16BE(raw[40:], 0x55c4)
	pio.PutI16BE(raw[42:], 0x0102)
	return raw, MediaHeaderFields{
		Version:    1,
		Flags:      0x010203,
		CreateTime: mp4Time(create),
		ModifyTime: mp4Time(modify),
		TimeScale:  48000,
		Duration:   dur,
		Language:   0x55c4,
		Quality:    0x0102,
	}
}

func headerMatrix() [9]int32 {
	return [9]int32{0x00010000, 0x01020304, 0, 0, 0x00010000, 0, 0, 0, 0x40000000}
}

func putMatrix(b []byte, m [9]int32) {
	for i, v := range m {
		pio.PutI32BE(b[i*4:], v)
	}
}

func assertMovieHeader(t *testing.T, got, want MovieHeaderFields) {
	t.Helper()
	if got.Version != want.Version || got.Flags != want.Flags || got.TimeScale != want.TimeScale || got.Duration != want.Duration || got.NextTrackId != want.NextTrackId {
		t.Fatalf("got version=%d flags=%#x scale=%d duration=%#x next=%d", got.Version, got.Flags, got.TimeScale, got.Duration, got.NextTrackId)
	}
	if !got.CreateTime.Equal(want.CreateTime) || !got.ModifyTime.Equal(want.ModifyTime) {
		t.Fatalf("times create=%s modify=%s", got.CreateTime, got.ModifyTime)
	}
	if got.PreferredRate != want.PreferredRate || got.PreferredVolume != want.PreferredVolume {
		t.Fatalf("rate=%v volume=%v", got.PreferredRate, got.PreferredVolume)
	}
	if got.Matrix != want.Matrix {
		t.Fatalf("matrix = %#x", got.Matrix)
	}
	if !got.PreviewTime.Equal(want.PreviewTime) || !got.PreviewDuration.Equal(want.PreviewDuration) || !got.PosterTime.Equal(want.PosterTime) || !got.SelectionTime.Equal(want.SelectionTime) || !got.SelectionDuration.Equal(want.SelectionDuration) || !got.CurrentTime.Equal(want.CurrentTime) {
		t.Fatalf("preview/poster/selection/current = %s %s %s %s %s %s", got.PreviewTime, got.PreviewDuration, got.PosterTime, got.SelectionTime, got.SelectionDuration, got.CurrentTime)
	}
}

func assertTrackHeader(t *testing.T, got, want TrackHeaderFields) {
	t.Helper()
	if got.Version != want.Version || got.Flags != want.Flags || got.TrackId != want.TrackId || got.Duration != want.Duration {
		t.Fatalf("got version=%d flags=%#x id=%d duration=%#x", got.Version, got.Flags, got.TrackId, got.Duration)
	}
	if !got.CreateTime.Equal(want.CreateTime) || !got.ModifyTime.Equal(want.ModifyTime) {
		t.Fatalf("times create=%s modify=%s", got.CreateTime, got.ModifyTime)
	}
	if got.Layer != want.Layer || got.AlternateGroup != want.AlternateGroup || got.Volume != want.Volume {
		t.Fatalf("layer=%d group=%d volume=%v", got.Layer, got.AlternateGroup, got.Volume)
	}
	if got.Matrix != want.Matrix || got.TrackWidth != want.TrackWidth || got.TrackHeight != want.TrackHeight {
		t.Fatalf("matrix=%#x size=%v x %v", got.Matrix, got.TrackWidth, got.TrackHeight)
	}
}

func assertMediaHeader(t *testing.T, got, want MediaHeaderFields) {
	t.Helper()
	if got.Version != want.Version || got.Flags != want.Flags || got.TimeScale != want.TimeScale || got.Duration != want.Duration || got.Language != want.Language || got.Quality != want.Quality {
		t.Fatalf("got %+v", got)
	}
	if !got.CreateTime.Equal(want.CreateTime) || !got.ModifyTime.Equal(want.ModifyTime) {
		t.Fatalf("times create=%s modify=%s", got.CreateTime, got.ModifyTime)
	}
}
