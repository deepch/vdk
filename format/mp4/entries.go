package mp4

import (
	"errors"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/codec/opusparser"
	"github.com/deepch/vdk/format/mp4/mp4io"
	"github.com/deepch/vdk/utils/bits/pio"
)

// ErrInBandConfig reports that parameter sets are carried in the samples.
var ErrInBandConfig = errors.New("mp4: parameter sets are carried in the samples")

// ErrEncrypted reports an encv or enca sample entry.
var ErrEncrypted = errors.New("mp4: encrypted sample entry")

// ErrUnsupportedSample reports a sample entry CodecDataFromTrack does not read.
var ErrUnsupportedSample = errors.New("mp4: unsupported sample entry")

// visualSampleEntryLen is the fixed VisualSampleEntry prefix, including the 8-byte box header.
const visualSampleEntryLen = 86

// audioSampleEntryLen is the fixed AudioSampleEntry prefix, including the 8-byte box header.
const audioSampleEntryLen = 36

// CodecDataFromTrack builds codec data from a track's sample entry.
// An avc3 entry with an avcC uses the same H.264 path as avc1.
// An avc3 entry with no avcC returns ErrInBandConfig. Samples are not read.
// An Opus entry is read from its dOps box.
func CodecDataFromTrack(trak *mp4io.Track) (av.CodecData, error) {
	sample := sampleTable(trak)
	if sample == nil || sample.SampleDesc == nil {
		return nil, ErrUnsupportedSample
	}
	desc := sample.SampleDesc
	switch {
	case desc.AVC1Desc != nil:
		var data []byte
		if conf := trak.GetAVC1Conf(); conf != nil {
			data = conf.Data
		}
		return h264parser.NewCodecDataFromAVCDecoderConfRecord(data)
	case desc.HV1Desc != nil:
		var data []byte
		if conf := trak.GetHV1Conf(); conf != nil {
			data = conf.Data
		}
		return h265parser.NewCodecDataFromAVCDecoderConfRecord(data)
	case desc.MP4ADesc != nil:
		esds := trak.GetElemStreamDesc()
		if esds == nil {
			return nil, ErrUnsupportedSample
		}
		return aacparser.NewCodecDataFromMPEG4AudioConfigBytes(esds.DecConfig)
	case desc.G711Desc != nil:
		cd := g711CodecData(sample)
		if cd == nil {
			return nil, ErrUnsupportedSample
		}
		return cd, nil
	default:
		return unknownSample(desc)
	}
}

func sampleTable(trak *mp4io.Track) *mp4io.SampleTable {
	if trak == nil || trak.Media == nil || trak.Media.Info == nil {
		return nil
	}
	return trak.Media.Info.Sample
}

func unknownSample(desc *mp4io.SampleDesc) (av.CodecData, error) {
	if len(desc.Unknowns) == 0 {
		return nil, ErrUnsupportedSample
	}
	atom := desc.Unknowns[0]
	switch atom.Tag() {
	case mp4io.StringToTag("encv"), mp4io.StringToTag("enca"):
		return nil, ErrEncrypted
	case mp4io.StringToTag("avc3"):
		return avc3CodecData(atom)
	case mp4io.StringToTag("Opus"):
		return opusCodecData(atom)
	default:
		// AV1, VP9, and AC-3 have no reader here.
		return nil, ErrUnsupportedSample
	}
}

func avc3CodecData(atom mp4io.Atom) (av.CodecData, error) {
	box, ok, err := childBox(sampleEntryBytes(atom), visualSampleEntryLen, mp4io.AVCC)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInBandConfig
	}
	return h264parser.NewCodecDataFromAVCDecoderConfRecord(box[8:])
}

func opusCodecData(atom mp4io.Atom) (av.CodecData, error) {
	box, ok, err := childBox(sampleEntryBytes(atom), audioSampleEntryLen, mp4io.DOPS)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrUnsupportedSample
	}
	spec, err := mp4io.ParseOpusSpecific(box)
	if err != nil {
		return nil, err
	}
	return opusparser.NewCodecData(int(spec.OutputChannelCount)), nil
}

func sampleEntryBytes(atom mp4io.Atom) []byte {
	dummy, ok := atom.(*mp4io.Dummy)
	if !ok || dummy == nil {
		return nil
	}
	return dummy.Data
}

// childBox returns one child box, including its 8-byte size and type.
// header is the fixed sample-entry prefix. The scan stays inside b.
func childBox(b []byte, header int, tag mp4io.Tag) ([]byte, bool, error) {
	if header < 0 || len(b) < header {
		return nil, false, nil
	}
	for n := header; n+8 <= len(b); {
		size := int(pio.U32BE(b[n:]))
		if size < 8 || n+size > len(b) {
			return nil, false, errors.New("mp4: invalid sample entry box")
		}
		if mp4io.Tag(pio.U32BE(b[n+4:])) == tag {
			return b[n : n+size], true, nil
		}
		n += size
	}
	return nil, false, nil
}
