package mkv

import (
	"encoding/binary"
	"fmt"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/mkv/mkvio"
)

// CodecTypes lists the codecs the muxer writes and the demuxer reads.
var CodecTypes = []av.CodecType{av.H264, av.H265, av.AAC, av.PCM_ALAW, av.PCM_MULAW, av.PCM, av.OPUS}

// trackInfo is a TrackEntry, shared by the muxer and the demuxer.
type trackInfo struct {
	number          uint64
	typ             uint64
	codecID         string
	private         []byte
	width, height   uint64
	sampleRate      float64
	channels        uint64
	bitDepth        uint64
	defaultDuration uint64 // ns
	// header stripping (ContentCompAlgo 3): bytes removed from every frame
	stripped []byte
	// set when the track cannot be decoded (encryption, zlib, ...)
	unsupported string
}

// newTrackInfo describes a stream for the muxer.
func newTrackInfo(cd av.CodecData) (t trackInfo, err error) {
	switch cd.Type() {
	case av.H264:
		c, ok := cd.(h264parser.CodecData)
		if !ok {
			return t, fmt.Errorf("mkv: H264 codec data is %T, want h264parser.CodecData", cd)
		}
		t.typ, t.codecID, t.private = mkvio.TrackTypeVideo, mkvio.CodecH264, c.AVCDecoderConfRecordBytes()
		t.width, t.height = uint64(c.Width()), uint64(c.Height())
	case av.H265:
		c, ok := cd.(h265parser.CodecData)
		if !ok {
			return t, fmt.Errorf("mkv: H265 codec data is %T, want h265parser.CodecData", cd)
		}
		t.typ, t.codecID, t.private = mkvio.TrackTypeVideo, mkvio.CodecH265, c.AVCDecoderConfRecordBytes()
		t.width, t.height = uint64(c.Width()), uint64(c.Height())
	case av.AAC:
		c, ok := cd.(aacparser.CodecData)
		if !ok {
			return t, fmt.Errorf("mkv: AAC codec data is %T, want aacparser.CodecData", cd)
		}
		t.typ, t.codecID, t.private = mkvio.TrackTypeAudio, mkvio.CodecAAC, c.MPEG4AudioConfigBytes()
		t.sampleRate, t.channels = float64(c.SampleRate()), uint64(c.ChannelLayout().Count())
	case av.PCM_ALAW, av.PCM_MULAW:
		a := cd.(av.AudioCodecData)
		tag := uint16(mkvio.WaveFormatALaw)
		if cd.Type() == av.PCM_MULAW {
			tag = mkvio.WaveFormatMULaw
		}
		ch := uint16(a.ChannelLayout().Count())
		wf := mkvio.WaveFormatEx{
			FormatTag:      tag,
			Channels:       ch,
			SamplesPerSec:  uint32(a.SampleRate()),
			AvgBytesPerSec: uint32(a.SampleRate()) * uint32(ch),
			BlockAlign:     ch,
			BitsPerSample:  8,
		}
		t.typ, t.codecID, t.private = mkvio.TrackTypeAudio, mkvio.CodecACM, wf.Marshal()
		t.sampleRate, t.channels, t.bitDepth = float64(a.SampleRate()), uint64(ch), 8
	case av.PCM:
		// av.PCM is RTP L16: signed 16-bit big endian
		a := cd.(av.AudioCodecData)
		t.typ, t.codecID = mkvio.TrackTypeAudio, mkvio.CodecPCMBig
		t.sampleRate, t.channels, t.bitDepth = float64(a.SampleRate()), uint64(a.ChannelLayout().Count()), 16
	case av.OPUS:
		a := cd.(av.AudioCodecData)
		ch := a.ChannelLayout().Count()
		if ch > 2 {
			return t, fmt.Errorf("mkv: Opus with %d channels is not supported", ch)
		}
		head := []byte("OpusHead\x01")
		head = append(head, byte(ch), 0, 0) // channels, pre-skip
		head = binary.LittleEndian.AppendUint32(head, uint32(a.SampleRate()))
		head = append(head, 0, 0, 0) // gain, mapping family 0
		t.typ, t.codecID, t.private = mkvio.TrackTypeAudio, mkvio.CodecOpus, head
		t.sampleRate, t.channels = 48000, uint64(ch)
	default:
		return t, fmt.Errorf("mkv: codec type %v is not supported", cd.Type())
	}
	if t.typ == mkvio.TrackTypeAudio && t.channels == 0 {
		t.channels = 1
	}
	return t, nil
}

// appendTrackEntry codes the TrackEntry.
func (t trackInfo) appendTrackEntry(b []byte) []byte {
	var e []byte
	e = mkvio.AppendUint(e, mkvio.TrackNumber, t.number)
	e = mkvio.AppendUint(e, mkvio.TrackUID, t.number)
	e = mkvio.AppendUint(e, mkvio.TrackType, t.typ)
	e = mkvio.AppendUint(e, mkvio.FlagLacing, 0)
	e = mkvio.AppendString(e, mkvio.Language, "und")
	e = mkvio.AppendString(e, mkvio.CodecID, t.codecID)
	if len(t.private) > 0 {
		e = mkvio.AppendBinary(e, mkvio.CodecPrivate, t.private)
	}
	if t.typ == mkvio.TrackTypeVideo {
		var v []byte
		v = mkvio.AppendUint(v, mkvio.PixelWidth, t.width)
		v = mkvio.AppendUint(v, mkvio.PixelHeight, t.height)
		e = mkvio.AppendMaster(e, mkvio.Video, v)
	} else {
		var a []byte
		a = mkvio.AppendFloat(a, mkvio.SamplingFrequency, t.sampleRate)
		a = mkvio.AppendUint(a, mkvio.Channels, t.channels)
		if t.bitDepth > 0 {
			a = mkvio.AppendUint(a, mkvio.BitDepth, t.bitDepth)
		}
		e = mkvio.AppendMaster(e, mkvio.Audio, a)
	}
	return mkvio.AppendMaster(b, mkvio.TrackEntry, e)
}

// parseTrackEntry decodes a TrackEntry.
func parseTrackEntry(data []byte) (t trackInfo, err error) {
	els, err := mkvio.Children(data)
	if err != nil {
		return t, err
	}
	t.channels = 1
	t.sampleRate = 8000
	for _, el := range els {
		switch el.ID {
		case mkvio.TrackNumber:
			t.number, err = mkvio.Uint(el.Data)
		case mkvio.TrackType:
			t.typ, err = mkvio.Uint(el.Data)
		case mkvio.CodecID:
			t.codecID = mkvio.String(el.Data)
		case mkvio.CodecPrivate:
			t.private = el.Data
		case mkvio.DefaultDuration:
			t.defaultDuration, err = mkvio.Uint(el.Data)
		case mkvio.Video:
			err = eachChild(el.Data, func(c mkvio.Element) (err error) {
				switch c.ID {
				case mkvio.PixelWidth:
					t.width, err = mkvio.Uint(c.Data)
				case mkvio.PixelHeight:
					t.height, err = mkvio.Uint(c.Data)
				}
				return
			})
		case mkvio.Audio:
			err = eachChild(el.Data, func(c mkvio.Element) (err error) {
				switch c.ID {
				case mkvio.SamplingFrequency:
					t.sampleRate, err = mkvio.Float(c.Data)
				case mkvio.Channels:
					t.channels, err = mkvio.Uint(c.Data)
				case mkvio.BitDepth:
					t.bitDepth, err = mkvio.Uint(c.Data)
				}
				return
			})
		case mkvio.ContentEncodings:
			err = t.parseContentEncodings(el.Data)
		}
		if err != nil {
			return t, fmt.Errorf("mkv: TrackEntry element 0x%X: %w", el.ID, err)
		}
	}
	if t.number == 0 {
		return t, fmt.Errorf("mkv: TrackEntry without a TrackNumber")
	}
	return t, nil
}

func (t *trackInfo) parseContentEncodings(data []byte) error {
	return eachChild(data, func(enc mkvio.Element) error {
		if enc.ID != mkvio.ContentEncoding {
			return nil
		}
		var typ uint64
		algo := uint64(0)
		var settings []byte
		compressed := false
		err := eachChild(enc.Data, func(c mkvio.Element) (err error) {
			switch c.ID {
			case mkvio.ContentEncodingType:
				typ, err = mkvio.Uint(c.Data)
			case mkvio.ContentCompression:
				compressed = true
				err = eachChild(c.Data, func(cc mkvio.Element) (err error) {
					switch cc.ID {
					case mkvio.ContentCompAlgo:
						algo, err = mkvio.Uint(cc.Data)
					case mkvio.ContentCompSettings:
						settings = cc.Data
					}
					return
				})
			}
			return
		})
		if err != nil {
			return err
		}
		switch {
		case typ != 0 || !compressed:
			t.unsupported = "encrypted"
		case algo == 3:
			t.stripped = append(t.stripped, settings...)
		default:
			t.unsupported = fmt.Sprintf("compressed (algorithm %d)", algo)
		}
		return nil
	})
}

func eachChild(data []byte, fn func(mkvio.Element) error) error {
	els, err := mkvio.Children(data)
	if err != nil {
		return err
	}
	for _, el := range els {
		if err := fn(el); err != nil {
			return err
		}
	}
	return nil
}

// codecData builds the stream description of a track read from a file.
func (t trackInfo) codecData() (av.CodecData, error) {
	if t.unsupported != "" {
		return nil, fmt.Errorf("mkv: track %d is %s", t.number, t.unsupported)
	}
	switch t.codecID {
	case mkvio.CodecH264:
		return h264parser.NewCodecDataFromAVCDecoderConfRecord(t.private)
	case mkvio.CodecH265:
		return h265parser.NewCodecDataFromAVCDecoderConfRecord(t.private)
	case mkvio.CodecAAC:
		return aacparser.NewCodecDataFromMPEG4AudioConfigBytes(t.private)
	case mkvio.CodecACM:
		wf, err := mkvio.ParseWaveFormatEx(t.private)
		if err != nil {
			return nil, err
		}
		if wf.SamplesPerSec != 8000 || wf.Channels != 1 {
			return nil, fmt.Errorf("mkv: G.711 at %d Hz, %d channels: only 8000 Hz mono is supported", wf.SamplesPerSec, wf.Channels)
		}
		switch wf.FormatTag {
		case mkvio.WaveFormatALaw:
			return codec.NewPCMAlawCodecData(), nil
		case mkvio.WaveFormatMULaw:
			return codec.NewPCMMulawCodecData(), nil
		}
		return nil, fmt.Errorf("mkv: A_MS/ACM format tag %d is not supported", wf.FormatTag)
	case mkvio.CodecPCMBig:
		if t.bitDepth != 16 || t.sampleRate != 8000 || t.channels != 1 {
			return nil, fmt.Errorf("mkv: PCM of %d bits at %v Hz, %d channels: only 16-bit 8000 Hz mono is supported", t.bitDepth, t.sampleRate, t.channels)
		}
		return codec.NewPCMCodecData(), nil
	case mkvio.CodecOpus:
		layout := av.CH_MONO
		if t.channels == 2 {
			layout = av.CH_STEREO
		} else if t.channels != 1 {
			return nil, fmt.Errorf("mkv: Opus with %d channels is not supported", t.channels)
		}
		rate := 48000
		if len(t.private) >= 16 && string(t.private[:8]) == "OpusHead" {
			if r := binary.LittleEndian.Uint32(t.private[12:]); r > 0 {
				rate = int(r)
			}
		}
		return codec.NewOpusCodecData(rate, layout), nil
	}
	return nil, fmt.Errorf("mkv: codec %q is not supported", t.codecID)
}
