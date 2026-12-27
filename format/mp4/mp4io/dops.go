package mp4io

import "github.com/deepch/vdk/utils/bits/pio"

// DOPS is the OpusSpecificBox ('dOps').
const DOPS = Tag(0x644f7073)

// OpusSpecific is a dOps box.
// OutputGain is signed.
// ChannelMapping is set only when ChannelMappingFamily is not 0.
type OpusSpecific struct {
	Version              uint8
	OutputChannelCount   uint8
	PreSkip              uint16
	InputSampleRate      uint32
	OutputGain           int16
	ChannelMappingFamily uint8
	StreamCount          uint8
	CoupledCount         uint8
	ChannelMapping       []byte
}

// ParseOpusSpecific reads a dOps box from b.
// b includes the 8-byte size and type.
// Version 0 stores the channel count, pre-skip, input sample rate, and output gain.
// A version other than 0, a buffer shorter than those fields, or a truncated
// channel mapping table returns an error.
func ParseOpusSpecific(b []byte) (OpusSpecific, error) {
	var spec OpusSpecific
	if err := needHeaderBytes(b, 0, 8, 0, "dOps"); err != nil {
		return spec, err
	}
	size := int(pio.U32BE(b))
	if size < 8 || size > len(b) {
		return spec, parseErr("dOps", 0, nil)
	}
	if Tag(pio.U32BE(b[4:])) != DOPS {
		return spec, parseErr("dOps", 4, nil)
	}
	const fixed = 11
	if size < 8+fixed {
		return spec, parseErr("OpusSpecific", 8, nil)
	}
	spec.Version = b[8]
	if spec.Version != 0 {
		return spec, parseErr("Version", 8, nil)
	}
	spec.OutputChannelCount = b[9]
	spec.PreSkip = pio.U16BE(b[10:])
	spec.InputSampleRate = pio.U32BE(b[12:])
	spec.OutputGain = pio.I16BE(b[16:])
	spec.ChannelMappingFamily = b[18]
	if spec.ChannelMappingFamily == 0 {
		return spec, nil
	}
	table := 2 + int(spec.OutputChannelCount)
	if size < 8+fixed+table {
		return spec, parseErr("ChannelMapping", 19, nil)
	}
	spec.StreamCount = b[19]
	spec.CoupledCount = b[20]
	spec.ChannelMapping = append([]byte(nil), b[21:21+int(spec.OutputChannelCount)]...)
	return spec, nil
}
