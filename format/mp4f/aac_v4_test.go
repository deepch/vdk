package mp4f

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
)

func TestWritePacket4AACTiming(t *testing.T) {
	for _, rate := range []int64{44100, 48000} {
		for _, samples := range []int64{960, 1024} {
			t.Run(fmt.Sprintf("%dHz/%d", rate, samples), func(t *testing.T) {
				m := NewMuxer(nil)
				codec := aacparser.CodecData{Config: aacparser.MPEG4AudioConfig{SampleRate: int(rate)}}
				if err := m.WriteHeader([]av.CodecData{codec}); err != nil {
					t.Fatal(err)
				}
				// Derive absolute timestamps from sample counts to avoid accumulating
				// the sub-nanosecond truncation in the packet duration.
				at := func(ticks int64) time.Duration {
					return time.Duration(ticks) * time.Second / time.Duration(rate)
				}
				const count = 257
				var elapsed int64
				offset := 7 * time.Second
				for frag := 0; frag < 800; frag++ {
					if frag == 400 {
						// Jump beyond the range of a direct nanoseconds * rate product.
						offset += 72 * time.Hour
					}
					start := elapsed + int64(offset/time.Second)*rate
					for i := 0; i < count; i++ {
						pkt := av.Packet{Time: offset + at(elapsed), Duration: at(samples), Data: []byte{1}}
						if err := m.WritePacket4(pkt); err != nil {
							t.Fatal(err)
						}
						elapsed += samples
					}
					out := m.Finalize()
					be := binary.BigEndian
					_, run, ok := bytes.Cut(out, []byte("trun"))
					// V4 writes flags, count, data offset and first sample flags,
					// then duration, size and composition offset for each sample.
					if !ok || len(run) < 16+12*count || be.Uint32(run[:4]) != 0xb05 || be.Uint32(run[4:8]) != count {
						t.Fatalf("fragment %d: unexpected trun", frag)
					}
					for i := 0; i < count; i++ {
						if got := be.Uint32(run[16+12*i:]); int64(got) != samples {
							t.Fatalf("fragment %d sample %d: duration %d, want %d", frag, i, got, samples)
						}
					}
					if got := m.streams[0].dts; got != elapsed {
						t.Fatalf("fragment %d: dts %d, want %d", frag, got, elapsed)
					}
					_, tfdt, ok := bytes.Cut(out, []byte("tfdt"))
					if !ok || len(tfdt) < 12 || tfdt[0] != 1 {
						t.Fatalf("fragment %d: missing version 1 tfdt", frag)
					}
					if got := be.Uint64(tfdt[4:]); got != uint64(start) {
						t.Fatalf("fragment %d: tfdt %d, want %d", frag, got, start)
					}
				}
			})
		}
	}
}
