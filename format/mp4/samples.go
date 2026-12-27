package mp4

import (
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/deepch/vdk/format/mp4/mp4io"
)

// Sample is the file position and size of one media sample.
type Sample struct {
	Offset int64
	Size   uint32
}

// SamplesFromTable expands a sample-to-chunk table, a sample-size table,
// and chunk file offsets into one Sample per media sample.
// offsets are chunk positions from an stco table or a co64 table.
// A non-zero stsz sample size is the size of every sample.
// Otherwise each sample takes the next stsz entry.
func SamplesFromTable(stsc *mp4io.SampleToChunk, stsz *mp4io.SampleSize, offsets []int64) (samples []Sample, err error) {
	if stsc == nil || stsz == nil {
		return nil, fmt.Errorf("mp4: sample table missing")
	}
	if len(offsets) == 0 {
		return []Sample{}, nil
	}
	if len(stsc.Entries) == 0 {
		return nil, fmt.Errorf("mp4: sample to chunk missing")
	}

	samples = []Sample{}
	chunkGroup := 0
	sampleIndex := 0
	for chunkIndex, chunkOff := range offsets {
		if chunkGroup+1 < len(stsc.Entries) &&
			uint32(chunkIndex+1) == stsc.Entries[chunkGroup+1].FirstChunk {
			chunkGroup++
		}
		perChunk := stsc.Entries[chunkGroup].SamplesPerChunk
		rel := int64(0)
		for range perChunk {
			var size uint32
			if stsz.SampleSize != 0 {
				size = stsz.SampleSize
			} else {
				if sampleIndex >= len(stsz.Entries) {
					return nil, fmt.Errorf("mp4: sample size missing")
				}
				size = stsz.Entries[sampleIndex]
			}
			if rel > math.MaxInt64-int64(size) || chunkOff > math.MaxInt64-rel {
				return nil, fmt.Errorf("mp4: sample offset overflow")
			}
			samples = append(samples, Sample{Offset: chunkOff + rel, Size: size})
			rel += int64(size)
			sampleIndex++
		}
	}
	return samples, nil
}

// ReadClipped reads the bytes of sample from r.
// mdatEnd is the file offset of the first byte after mdat.
// A sample that runs past mdatEnd, or past the end of the file, is clipped
// to the bytes that are present. short is true when the sample was short.
func ReadClipped(r io.ReaderAt, sample Sample, mdatEnd int64) (data []byte, short bool, err error) {
	if sample.Offset < 0 || mdatEnd < 0 {
		return nil, false, fmt.Errorf("mp4: negative offset")
	}
	if sample.Size == 0 {
		return []byte{}, false, nil
	}
	if sample.Offset >= mdatEnd {
		return []byte{}, true, nil
	}

	want := int64(sample.Size)
	if sample.Offset > math.MaxInt64-want || sample.Offset+want > mdatEnd {
		want = mdatEnd - sample.Offset
		short = true
	}
	buf := make([]byte, want)
	n, err := r.ReadAt(buf, sample.Offset)
	if n < len(buf) {
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return buf[:n], true, nil
		}
		return nil, false, err
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	return buf, short, nil
}
