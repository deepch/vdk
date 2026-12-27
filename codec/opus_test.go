package codec

import (
	"testing"
	"time"

	"github.com/deepch/vdk/av"
)

func TestOpusPacketDuration(t *testing.T) {
	c := NewOpusCodecData(48000, av.CH_STEREO)
	ms := time.Millisecond
	for _, tt := range []struct {
		data []byte
		want time.Duration
	}{
		{nil, 20 * ms},
		{[]byte{31<<3 | 0}, 20 * ms},                 // CELT 20 ms, 1 frame
		{[]byte{29<<3 | 0}, 5 * ms},                  // CELT 5 ms (#32)
		{[]byte{28<<3 | 0}, 2500 * time.Microsecond}, // CELT 2.5 ms
		{[]byte{1<<3 | 1}, 40 * ms},                  // SILK 20 ms, 2 frames
		{[]byte{3<<3 | 3, 2}, 120 * ms},              // SILK 60 ms, 2 frames
		{[]byte{13<<3 | 0}, 20 * ms},                 // Hybrid 20 ms
		{[]byte{3<<3 | 3, 48}, 20 * ms},              // invalid frame count
	} {
		if got, _ := c.PacketDuration(tt.data); got != tt.want {
			t.Errorf("%x: %v, want %v", tt.data, got, tt.want)
		}
	}
}

func TestStrictOpusPacketDuration(t *testing.T) {
	ms := time.Millisecond
	for _, tt := range []struct {
		p    []byte
		want time.Duration
	}{
		{[]byte{28 << 3}, 2500 * time.Microsecond},
		{[]byte{1, 1, 2}, 20 * ms},
		{[]byte{2, 1, 2, 3, 4}, 20 * ms},
		{[]byte{3, 0x83, 1, 1, 1, 2, 3}, 30 * ms},
		{[]byte{3, 0x42, 1, 1, 2, 0}, 20 * ms},
		{append([]byte{3, 0x41, 255, 0}, make([]byte, 254)...), 10 * ms},
		{append([]byte{2, 252, 0}, make([]byte, 252)...), 20 * ms},
		{[]byte{28<<3 | 3, 48}, 120 * ms},
		{nil, 0}, {[]byte{1, 0}, 0}, {[]byte{2}, 0}, {[]byte{2, 252}, 0}, {[]byte{2, 4, 0}, 0},
		{[]byte{3}, 0}, {[]byte{3, 0}, 0}, {[]byte{3, 13}, 0}, {[]byte{3, 0x82}, 0},
		{[]byte{3, 0x41, 2, 0}, 0}, {[]byte{3, 0x41, 255}, 0}, {make([]byte, 1277), 0},
	} {
		if got := OpusPacketDuration(tt.p); got != tt.want {
			t.Errorf("TOC %x (%d bytes): got %v want %v", tt.p[:min(4, len(tt.p))], len(tt.p), got, tt.want)
		}
	}
}
