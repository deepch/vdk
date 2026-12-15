package codec

import (
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/fake"
)

type OpusCodecData struct {
	typ            av.CodecType
	SampleRate_    int
	ChannelLayout_ av.ChannelLayout
}

func (self OpusCodecData) Type() av.CodecType {
	return self.typ
}

func (self OpusCodecData) SampleRate() int {
	return self.SampleRate_
}

func (self OpusCodecData) ChannelLayout() av.ChannelLayout {
	return self.ChannelLayout_
}

// PacketDuration reads the Opus TOC byte (RFC 6716, section 3.1): frame
// size from the configuration, frame count from the code. Empty or
// malformed packets count as 20 ms.
func (self OpusCodecData) PacketDuration(data []byte) (time.Duration, error) {
	if d := opusTOCDuration(data); d != 0 {
		return d, nil
	}
	return 20 * time.Millisecond, nil
}

func opusTOCDuration(data []byte) time.Duration {
	if len(data) == 0 {
		return 0
	}
	config := data[0] >> 3
	var frame time.Duration
	switch {
	case config < 12: // SILK: 10, 20, 40, 60 ms
		frame = [...]time.Duration{10, 20, 40, 60}[config%4] * time.Millisecond
	case config < 16: // Hybrid: 10, 20 ms
		frame = [...]time.Duration{10, 20}[config%2] * time.Millisecond
	default: // CELT: 2.5, 5, 10, 20 ms
		frame = [...]time.Duration{2500, 5000, 10000, 20000}[config%4] * time.Microsecond
	}
	frames := 1
	switch data[0] & 3 {
	case 1, 2:
		frames = 2
	case 3:
		if len(data) < 2 {
			return 0
		}
		frames = int(data[1] & 0x3f)
	}
	if d := frame * time.Duration(frames); d > 0 && d <= 120*time.Millisecond {
		return d
	}
	return 0
}

func (self OpusCodecData) SampleFormat() av.SampleFormat {
	return av.FLT
}

type PCMUCodecData struct {
	typ av.CodecType
}

func (self PCMUCodecData) Type() av.CodecType {
	return self.typ
}

func (self PCMUCodecData) SampleRate() int {
	return 8000
}

func (self PCMUCodecData) ChannelLayout() av.ChannelLayout {
	return av.CH_MONO
}

func (self PCMUCodecData) SampleFormat() av.SampleFormat {
	return av.S16
}

func (self PCMUCodecData) PacketDuration(data []byte) (time.Duration, error) {
	return time.Duration(len(data)) * time.Second / time.Duration(8000), nil
}

func NewPCMMulawCodecData() av.AudioCodecData {
	return PCMUCodecData{
		typ: av.PCM_MULAW,
	}
}

func NewPCMCodecData() av.AudioCodecData {
	return PCMUCodecData{
		typ: av.PCM,
	}
}

func NewPCMAlawCodecData() av.AudioCodecData {
	return PCMUCodecData{
		typ: av.PCM_ALAW,
	}
}
func NewOpusCodecData(sr int, cc av.ChannelLayout) av.AudioCodecData {
	return OpusCodecData{
		typ:            av.OPUS,
		SampleRate_:    sr,
		ChannelLayout_: cc,
	}
}

type SpeexCodecData struct {
	fake.CodecData
}

func (self SpeexCodecData) PacketDuration(data []byte) (time.Duration, error) {
	return time.Millisecond * 20, nil
}

func NewSpeexCodecData(sr int, cl av.ChannelLayout) SpeexCodecData {
	codec := SpeexCodecData{}
	codec.CodecType_ = av.SPEEX
	codec.SampleFormat_ = av.S16
	codec.SampleRate_ = sr
	codec.ChannelLayout_ = cl
	return codec
}
