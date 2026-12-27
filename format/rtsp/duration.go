package rtsp

import (
	"math"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

// Use only the current complete media unit. RTP gaps include lost packets
// and silence, and the next timestamp may not be available yet.
func (s *Stream) audioDuration(pt byte, data []byte) time.Duration {
	if int(pt) != s.Sdp.PayloadType {
		return 0
	}
	switch s.Sdp.Type {
	case av.AAC:
		return s.aacDuration
	case av.OPUS:
		return codec.OpusPacketDuration(data)
	case av.PCM_ALAW, av.PCM_MULAW, 0: // Static payloads need no rtpmap.
		if (pt == 0 || pt == 8) && s.timeScale() == 8000 {
			return time.Duration(len(data)) * time.Second / 8000
		}
	}
	return 0
}

// Keep the exact RTP step separately: converting a truncated duration
// back to ticks loses a sample at common rates such as 48 kHz.
func aacTiming(m sdp.Media, ticks int64) (time.Duration, uint32) {
	if ticks < 0 || uint64(ticks) > math.MaxInt32 {
		return 0, 0
	}
	var asc time.Duration
	var step uint32
	// Only a complete, simple AAC-LC GASpecificConfig. The general
	// MPEG4AudioConfig parser stops before frameLengthFlag (960 vs 1024).
	if len(m.Config) == 2 && m.Config[1]&3 == 0 {
		c, err := aacparser.ParseMPEG4AudioConfigBytes(m.Config)
		if err == nil && c.ObjectType == 2 && c.ChannelConfig >= 1 && c.ChannelConfig <= 7 && c.SampleRate > 0 {
			samples := 1024
			if m.Config[1]&4 != 0 {
				samples = 960
			}
			asc = time.Duration(samples) * time.Second / time.Duration(c.SampleRate)
			if m.TimeScale > 0 && int64(m.TimeScale) <= 1<<32-1 {
				n := uint64(samples) * uint64(m.TimeScale)
				rate := uint64(c.SampleRate)
				if n%rate == 0 {
					if n/rate > math.MaxInt32 {
						return 0, 0
					}
					step = uint32(n / rate)
				}
			}
		}
	}
	if ticks == 0 {
		return asc, step
	}
	if m.TimeScale <= 0 || int64(m.TimeScale) > 1<<32-1 {
		return 0, 0
	}
	d := time.Duration(ticks) * time.Second / time.Duration(m.TimeScale)
	if asc != 0 && int64(step) != ticks {
		return 0, 0
	}
	return d, uint32(ticks)
}
