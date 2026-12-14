package mp4

import (
	"errors"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/mp4/mp4io"
)

// ErrInBandConfig reports that parameter sets are carried in the samples.
var ErrInBandConfig = errors.New("mp4: parameter sets are carried in the samples")

// ErrEncrypted reports an encv or enca sample entry.
var ErrEncrypted = errors.New("mp4: encrypted sample entry")

// ErrUnsupportedSample reports a sample entry CodecDataFromTrack does not read.
var ErrUnsupportedSample = errors.New("mp4: unsupported sample entry")

// CodecDataFromTrack builds codec data from a track's sample entry.
// avc3 and an Opus dOps box are not read here.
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
	// Opus, AV1, VP9, and AC-3 have no reader here.
	switch desc.Unknowns[0].Tag() {
	case mp4io.StringToTag("encv"), mp4io.StringToTag("enca"):
		return nil, ErrEncrypted
	default:
		return nil, ErrUnsupportedSample
	}
}
