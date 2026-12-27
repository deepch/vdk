package mp4io

import "github.com/deepch/vdk/utils/bits/pio"

// Edit is one elst entry.
// Duration is an unsigned segment duration.
// MediaTime is signed. Version 0 stores it in 32 bits and version 1 stores it in 64 bits.
// MediaRate is the 16-bit integer media rate. The 16-bit fraction after it is not stored.
type Edit struct {
	Duration  uint64
	MediaTime int64
	MediaRate int16
}

// ParseEditList reads an elst box from b.
// b includes the 8-byte size and type.
// Version 0 stores duration and media time in 32 bits.
// Version 1 stores duration and media time in 64 bits.
// Media time is signed.
// A version other than 0 or 1, or a buffer shorter than the fields for
// that version, returns an error.
// The list is not applied to samples.
func ParseEditList(b []byte) (uint8, []Edit, error) {
	if err := needHeaderBytes(b, 8, 1, 0, "Version"); err != nil {
		return 0, nil, err
	}
	version := b[8]
	if version > 1 {
		return version, nil, parseErr("Version", 8, nil)
	}
	if err := needHeaderBytes(b, 9, 3, 0, "Flags"); err != nil {
		return version, nil, err
	}
	if err := needHeaderBytes(b, 12, 4, 0, "EntryCount"); err != nil {
		return version, nil, err
	}
	count := pio.U32BE(b[12:])
	entrySize := 12
	if version == 1 {
		entrySize = 20
	}
	avail := len(b) - 16
	if uint64(count) > uint64(avail)/uint64(entrySize) {
		complete := int(uint64(avail) / uint64(entrySize))
		return version, nil, parseErr("Duration", 16+complete*entrySize, nil)
	}
	edits := make([]Edit, count)
	n := 16
	for i := range edits {
		if version == 1 {
			edits[i].Duration = pio.U64BE(b[n:])
			edits[i].MediaTime = pio.I64BE(b[n+8:])
			edits[i].MediaRate = pio.I16BE(b[n+16:])
		} else {
			edits[i].Duration = uint64(pio.U32BE(b[n:]))
			edits[i].MediaTime = int64(pio.I32BE(b[n+4:]))
			edits[i].MediaRate = pio.I16BE(b[n+8:])
		}
		n += entrySize
	}
	return version, edits, nil
}
