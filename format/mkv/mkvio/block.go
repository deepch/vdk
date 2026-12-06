package mkvio

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Block flags.
const (
	BlockKeyframe    = 0x80 // SimpleBlock only
	BlockInvisible   = 0x08
	BlockLacingMask  = 0x06
	BlockLacingXiph  = 0x02
	BlockLacingFixed = 0x04
	BlockLacingEBML  = 0x06
	BlockDiscardable = 0x01 // SimpleBlock only
)

// ErrBlock is returned for a malformed Block or SimpleBlock.
var ErrBlock = errors.New("mkvio: malformed block")

// BlockData is a decoded Block or SimpleBlock.
type BlockData struct {
	Track     uint64
	Timestamp int16 // relative to the cluster timestamp
	Flags     byte
	Frames    [][]byte // more than one when laced
}

// Keyframe reports the SimpleBlock keyframe flag.
func (b BlockData) Keyframe() bool { return b.Flags&BlockKeyframe != 0 }

// ParseBlock decodes the data of a Block or SimpleBlock, including lacing.
// Frames refer to data.
func ParseBlock(data []byte) (blk BlockData, err error) {
	track, n, err := ReadVint(data)
	if err != nil {
		return blk, fmt.Errorf("%w: track number: %v", ErrBlock, err)
	}
	data = data[n:]
	if len(data) < 3 {
		return blk, fmt.Errorf("%w: header too short", ErrBlock)
	}
	blk.Track = track
	blk.Timestamp = int16(binary.BigEndian.Uint16(data))
	blk.Flags = data[2]
	data = data[3:]
	if blk.Flags&BlockLacingMask == 0 {
		blk.Frames = [][]byte{data}
		return blk, nil
	}
	if len(data) < 1 {
		return blk, fmt.Errorf("%w: no lace count", ErrBlock)
	}
	count := int(data[0]) + 1
	data = data[1:]
	sizes := make([]int, count)
	switch blk.Flags & BlockLacingMask {
	case BlockLacingXiph:
		for i := 0; i < count-1; i++ {
			for {
				if len(data) == 0 {
					return blk, fmt.Errorf("%w: truncated Xiph lace", ErrBlock)
				}
				c := data[0]
				data = data[1:]
				sizes[i] += int(c)
				if c != 0xFF {
					break
				}
			}
		}
	case BlockLacingFixed:
		if len(data)%count != 0 {
			return blk, fmt.Errorf("%w: fixed lace of %d bytes in %d frames", ErrBlock, len(data), count)
		}
		for i := range sizes {
			sizes[i] = len(data) / count
		}
		count = 0 // sizes are all set
	case BlockLacingEBML:
		if count > 1 {
			v, n, err := ReadVint(data)
			if err != nil {
				return blk, fmt.Errorf("%w: EBML lace: %v", ErrBlock, err)
			}
			data = data[n:]
			sizes[0] = int(v)
			for i := 1; i < count-1; i++ {
				v, n, err := ReadVint(data)
				if err != nil {
					return blk, fmt.Errorf("%w: EBML lace: %v", ErrBlock, err)
				}
				data = data[n:]
				// signed difference: subtract the bias 2^(7n-1)-1
				sizes[i] = sizes[i-1] + int(int64(v)-(int64(1)<<(7*n-1)-1))
				if sizes[i] < 0 {
					return blk, fmt.Errorf("%w: negative EBML lace size", ErrBlock)
				}
			}
		}
	}
	if count > 0 {
		used := 0
		for _, s := range sizes[:count-1] {
			used += s
		}
		if used > len(data) {
			return blk, fmt.Errorf("%w: lace sizes exceed the block", ErrBlock)
		}
		sizes[count-1] = len(data) - used
	}
	blk.Frames = make([][]byte, len(sizes))
	for i, s := range sizes {
		blk.Frames[i] = data[:s]
		data = data[s:]
	}
	return blk, nil
}

// AppendSimpleBlock appends a SimpleBlock element with one frame.
func AppendSimpleBlock(b []byte, track uint64, timestamp int16, keyframe bool, frame []byte) []byte {
	trackLen := SizeLen(int64(track))
	b = AppendHeader(b, SimpleBlock, int64(trackLen+3+len(frame)))
	b = AppendSizeN(b, int64(track), trackLen)
	var flags byte
	if keyframe {
		flags |= BlockKeyframe
	}
	b = append(b, byte(uint16(timestamp)>>8), byte(timestamp), flags)
	return append(b, frame...)
}
