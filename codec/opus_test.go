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
