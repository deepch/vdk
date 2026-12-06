package mkvio

import (
	"encoding/binary"
	"fmt"
)

// WaveFormatEx is the WAVEFORMATEX structure that A_MS/ACM tracks carry in
// CodecPrivate (little endian).
type WaveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
}

// Marshal codes the structure with an empty extra part (cbSize = 0).
func (w WaveFormatEx) Marshal() []byte {
	b := make([]byte, 18)
	binary.LittleEndian.PutUint16(b[0:], w.FormatTag)
	binary.LittleEndian.PutUint16(b[2:], w.Channels)
	binary.LittleEndian.PutUint32(b[4:], w.SamplesPerSec)
	binary.LittleEndian.PutUint32(b[8:], w.AvgBytesPerSec)
	binary.LittleEndian.PutUint16(b[12:], w.BlockAlign)
	binary.LittleEndian.PutUint16(b[14:], w.BitsPerSample)
	return b
}

// ParseWaveFormatEx decodes a WAVEFORMATEX (the 16-byte WAVEFORMAT is
// accepted too).
func ParseWaveFormatEx(b []byte) (w WaveFormatEx, err error) {
	if len(b) < 16 {
		return w, fmt.Errorf("mkvio: WAVEFORMATEX of %d bytes", len(b))
	}
	w.FormatTag = binary.LittleEndian.Uint16(b[0:])
	w.Channels = binary.LittleEndian.Uint16(b[2:])
	w.SamplesPerSec = binary.LittleEndian.Uint32(b[4:])
	w.AvgBytesPerSec = binary.LittleEndian.Uint32(b[8:])
	w.BlockAlign = binary.LittleEndian.Uint16(b[12:])
	w.BitsPerSample = binary.LittleEndian.Uint16(b[14:])
	return w, nil
}
