package mp4

import (
	"fmt"
	"io"
	"math"

	"github.com/deepch/vdk/format/mp4/mp4io"
	"github.com/deepch/vdk/utils/bits/pio"
)

// sampleNonSync is the ISO sample_is_non_sync_sample bit.
const sampleNonSync uint32 = 0x00010000

// SampleRef is one media sample described by a movie fragment.
// Offset is the file position of the first sample byte.
// DTS and CTS are media timescale counts. CTS is DTS plus the
// composition offset from the track run. Key is false when the
// sample flags mark the sample as non-sync.
// Clipped is unused here: a short run is reported with
// io.ErrUnexpectedEOF, and this function does not read sample bytes.
type SampleRef struct {
	Offset  int64
	Size    uint32
	DTS     int64
	CTS     int64
	Key     bool
	Clipped bool
}

// SamplesFromFrag reads the samples in one movie fragment.
// moof is the moof box, including its size and type.
// moofOffset is the file offset of the first byte of that box.
// trex supplies a duration, size, or flags value when the track
// fragment header omits it.
//
// The trun flags select the fields present on every sample, which is
// the rule the fmp4 reader uses. mp4io.TrackFragRun.Unmarshal instead
// uses the first sample flags as the field mask of sample zero and
// panics when the run is short. A composition time is signed when the
// trun version is greater than 0. A trun that ends early returns the
// samples already built and io.ErrUnexpectedEOF.
func SamplesFromFrag(moof []byte, moofOffset int64, trex *mp4io.TrackExtend) ([]SampleRef, error) {
	if moofOffset < 0 {
		return nil, fmt.Errorf("mp4: negative offset")
	}
	if len(moof) < 8 {
		return nil, io.ErrUnexpectedEOF
	}
	total, header, tag, err := readBox(moof)
	if err != nil {
		return nil, err
	}
	if tag != mp4io.MOOF {
		return nil, fmt.Errorf("mp4: not a movie fragment")
	}
	avail := total
	cut := false
	if avail > len(moof) {
		avail = len(moof)
		cut = true
	}
	if header > avail {
		return nil, io.ErrUnexpectedEOF
	}
	w := &fragState{moofOffset: moofOffset, trex: trex}
	err = w.walk(moof[header:avail], w.traf)
	if err != nil {
		return w.samples, err
	}
	if cut {
		return w.samples, io.ErrUnexpectedEOF
	}
	return w.samples, nil
}

// fragState carries defaults and the running position across one moof.
type fragState struct {
	moofOffset   int64
	trex         *mp4io.TrackExtend
	samples      []SampleRef
	base         int64
	baseValid    bool
	dataEnd      int64
	dataEndValid bool
	inTrafRun    bool
	dts          int64
	dur          uint32
	size         uint32
	flags        uint32
	hasDur       bool
	hasSize      bool
	hasFlags     bool
	emptyDur     bool
}

func (w *fragState) traf(box []byte) error {
	_, header, _, err := readBox(box)
	if err != nil {
		return err
	}
	if header > len(box) {
		return io.ErrUnexpectedEOF
	}
	w.baseValid = false
	w.inTrafRun = false
	w.dts = 0
	w.hasDur = false
	w.hasSize = false
	w.hasFlags = false
	w.emptyDur = false
	return w.walk(box[header:], w.trafChild)
}

func (w *fragState) trafChild(box []byte) error {
	if len(box) < 8 {
		return io.ErrUnexpectedEOF
	}
	tag := mp4io.Tag(pio.U32BE(box[4:]))
	switch tag {
	case mp4io.TFHD:
		return w.parseTfhd(box)
	case mp4io.TFDT:
		dts, err := parseTfdt(box)
		if err != nil {
			return err
		}
		w.dts = dts
		return nil
	case mp4io.TRUN:
		more, err := w.parseTrun(box)
		w.samples = append(w.samples, more...)
		return err
	default:
		return nil
	}
}

func (w *fragState) walk(b []byte, visit func([]byte) error) error {
	for len(b) > 0 {
		if len(b) < 8 {
			return io.ErrUnexpectedEOF
		}
		total, header, _, err := readBox(b)
		if err != nil {
			return err
		}
		if header > len(b) || header > total {
			return io.ErrUnexpectedEOF
		}
		avail := total
		cut := false
		if avail > len(b) {
			avail = len(b)
			cut = true
		}
		if err := visit(b[:avail]); err != nil {
			return err
		}
		if cut {
			return io.ErrUnexpectedEOF
		}
		b = b[avail:]
	}
	return nil
}

func (w *fragState) parseTfhd(box []byte) error {
	_, header, _, err := readBox(box)
	if err != nil {
		return err
	}
	if len(box) < header+8 {
		return io.ErrUnexpectedEOF
	}
	flags := pio.U24BE(box[header+1:])
	n := header + 8
	w.emptyDur = flags&mp4io.TFHD_DURATION_IS_EMPTY != 0
	w.hasDur = false
	w.hasSize = false
	w.hasFlags = false
	if flags&mp4io.TFHD_BASE_DATA_OFFSET != 0 {
		if len(box) < n+8 {
			return io.ErrUnexpectedEOF
		}
		raw := pio.U64BE(box[n:])
		n += 8
		if raw > uint64(math.MaxInt64) {
			return fmt.Errorf("mp4: sample offset overflow")
		}
		w.base = int64(raw)
		w.baseValid = true
	} else if flags&mp4io.TFHD_DEFAULT_BASE_IS_MOOF != 0 {
		w.base = w.moofOffset
		w.baseValid = true
	}
	if flags&mp4io.TFHD_STSD_ID != 0 {
		if len(box) < n+4 {
			return io.ErrUnexpectedEOF
		}
		n += 4
	}
	if flags&mp4io.TFHD_DEFAULT_DURATION != 0 {
		if len(box) < n+4 {
			return io.ErrUnexpectedEOF
		}
		w.dur = pio.U32BE(box[n:])
		w.hasDur = true
		n += 4
	}
	if flags&mp4io.TFHD_DEFAULT_SIZE != 0 {
		if len(box) < n+4 {
			return io.ErrUnexpectedEOF
		}
		w.size = pio.U32BE(box[n:])
		w.hasSize = true
		n += 4
	}
	if flags&mp4io.TFHD_DEFAULT_FLAGS != 0 {
		if len(box) < n+4 {
			return io.ErrUnexpectedEOF
		}
		w.flags = pio.U32BE(box[n:])
		w.hasFlags = true
	}
	return nil
}

func parseTfdt(box []byte) (int64, error) {
	_, header, _, err := readBox(box)
	if err != nil {
		return 0, err
	}
	if len(box) < header+4 {
		return 0, io.ErrUnexpectedEOF
	}
	version := box[header]
	n := header + 4
	if version > 0 {
		if len(box) < n+8 {
			return 0, io.ErrUnexpectedEOF
		}
		raw := pio.U64BE(box[n:])
		if raw > uint64(math.MaxInt64) {
			return 0, fmt.Errorf("mp4: sample time overflow")
		}
		return int64(raw), nil
	}
	if len(box) < n+4 {
		return 0, io.ErrUnexpectedEOF
	}
	return int64(pio.U32BE(box[n:])), nil
}

func (w *fragState) parseTrun(box []byte) ([]SampleRef, error) {
	_, header, _, err := readBox(box)
	if err != nil {
		return nil, err
	}
	if len(box) < header+8 {
		return nil, io.ErrUnexpectedEOF
	}
	version := box[header]
	flags := pio.U24BE(box[header+1:])
	count := pio.U32BE(box[header+4:])
	n := header + 8

	var dataOff int64
	hasDataOff := flags&mp4io.TRUN_DATA_OFFSET != 0
	if hasDataOff {
		if len(box) < n+4 {
			return nil, io.ErrUnexpectedEOF
		}
		dataOff = int64(pio.I32BE(box[n:]))
		n += 4
	}
	var firstFlags uint32
	hasFirst := flags&mp4io.TRUN_FIRST_SAMPLE_FLAGS != 0
	if hasFirst {
		if len(box) < n+4 {
			return nil, io.ErrUnexpectedEOF
		}
		firstFlags = pio.U32BE(box[n:])
		n += 4
	}

	w.ensureBase()
	var start int64
	if hasDataOff {
		start, err = addInt64(w.base, dataOff)
		if err != nil {
			return nil, err
		}
	} else if w.inTrafRun {
		start = w.dataEnd
	} else {
		start = w.base
	}

	var out []SampleRef
	pos := start
	dts := w.dts
	for i := uint32(0); i < count; i++ {
		dur, size, sampleFlags, comp, err := w.readSample(box, &n, flags, version, i, hasFirst, firstFlags)
		if err != nil {
			return out, err
		}
		cts, err := addInt64(dts, comp)
		if err != nil {
			return out, fmt.Errorf("mp4: sample time overflow")
		}
		out = append(out, SampleRef{
			Offset: pos,
			Size:   size,
			DTS:    dts,
			CTS:    cts,
			Key:    sampleFlags&sampleNonSync == 0,
		})
		nextPos, err := addInt64(pos, int64(size))
		if err != nil {
			return out, err
		}
		nextDTS, err := addInt64(dts, int64(dur))
		if err != nil {
			return out, fmt.Errorf("mp4: sample time overflow")
		}
		pos = nextPos
		dts = nextDTS
		w.dataEnd = pos
		w.dataEndValid = true
		w.inTrafRun = true
		w.dts = dts
	}
	return out, nil
}

func (w *fragState) readSample(
	box []byte,
	n *int,
	flags uint32,
	version byte,
	i uint32,
	hasFirst bool,
	firstFlags uint32,
) (dur, size, sampleFlags uint32, comp int64, err error) {
	if flags&mp4io.TRUN_SAMPLE_DURATION != 0 {
		if len(box) < *n+4 {
			return 0, 0, 0, 0, io.ErrUnexpectedEOF
		}
		dur = pio.U32BE(box[*n:])
		*n += 4
	} else if w.emptyDur {
		dur = 0
	} else if w.hasDur {
		dur = w.dur
	} else if w.trex != nil {
		dur = w.trex.DefaultSampleDuration
	}

	if flags&mp4io.TRUN_SAMPLE_SIZE != 0 {
		if len(box) < *n+4 {
			return 0, 0, 0, 0, io.ErrUnexpectedEOF
		}
		size = pio.U32BE(box[*n:])
		*n += 4
	} else if w.hasSize {
		size = w.size
	} else if w.trex != nil {
		size = w.trex.DefaultSampleSize
	}

	haveFlags := false
	if flags&mp4io.TRUN_SAMPLE_FLAGS != 0 {
		if len(box) < *n+4 {
			return 0, 0, 0, 0, io.ErrUnexpectedEOF
		}
		sampleFlags = pio.U32BE(box[*n:])
		*n += 4
		haveFlags = true
	}
	if i == 0 && hasFirst {
		sampleFlags = firstFlags
		haveFlags = true
	}
	if !haveFlags {
		if w.hasFlags {
			sampleFlags = w.flags
		} else if w.trex != nil {
			sampleFlags = w.trex.DefaultSampleFlags
		}
	}

	if flags&mp4io.TRUN_SAMPLE_CTS != 0 {
		if len(box) < *n+4 {
			return 0, 0, 0, 0, io.ErrUnexpectedEOF
		}
		raw := pio.U32BE(box[*n:])
		*n += 4
		if version > 0 {
			comp = int64(int32(raw))
		} else {
			comp = int64(raw)
		}
	}
	return dur, size, sampleFlags, comp, nil
}

func (w *fragState) ensureBase() {
	if w.baseValid {
		return
	}
	if w.dataEndValid {
		w.base = w.dataEnd
	} else {
		w.base = w.moofOffset
	}
	w.baseValid = true
}

func readBox(b []byte) (total, header int, tag mp4io.Tag, err error) {
	if len(b) < 8 {
		return 0, 0, 0, io.ErrUnexpectedEOF
	}
	size32 := pio.U32BE(b[0:4])
	tag = mp4io.Tag(pio.U32BE(b[4:8]))
	switch size32 {
	case 0:
		return len(b), 8, tag, nil
	case 1:
		if len(b) < 16 {
			return 0, 8, tag, io.ErrUnexpectedEOF
		}
		raw := pio.U64BE(b[8:16])
		if raw < 16 || raw > uint64(math.MaxInt64) {
			return 0, 16, tag, fmt.Errorf("mp4: box size")
		}
		return int(raw), 16, tag, nil
	default:
		if size32 < 8 {
			return 0, 0, tag, fmt.Errorf("mp4: box size")
		}
		return int(size32), 8, tag, nil
	}
}

func addInt64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, fmt.Errorf("mp4: sample offset overflow")
	}
	return a + b, nil
}
