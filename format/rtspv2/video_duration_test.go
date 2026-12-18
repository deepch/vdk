package rtspv2

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
)

func TestVideoDuration(t *testing.T) {
	for _, tc := range []struct {
		name               string
		codec              av.CodecType
		single, start, end []byte
	}{
		{"H264", av.H264, []byte{0x65, 1}, []byte{0x7c, 0x85, 10}, []byte{0x7c, 0x45, 11}},
		{"H265", av.H265, []byte{0x26, 1, 1}, []byte{0x62, 1, 0x93, 10}, []byte{0x62, 1, 0x53, 11}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(tc.codec)
			send := func(seq uint16, ts, id uint32, n []byte, ms int) {
				t.Helper()
				b := rtpTCP(seq, ts, n)
				binary.BigEndian.PutUint32((*b)[12:], id)
				p, ok := c.RTPDemuxer(b)
				if ms < 0 {
					if ok || len(p) != 0 {
						t.Fatal("unexpected output for FU start")
					}
					return
				}
				if !ok || len(p) != 1 || p[0].Duration != time.Duration(ms)*time.Millisecond || p[0].Time != time.Duration(ts/90)*time.Millisecond {
					t.Fatalf("seq=%d ts=%d want %d ms, got %+v", seq, ts, ms, p)
				}
			}
			send(1, 0xfffff8f8, 0, tc.single, 0)
			send(2, 1800, 0, tc.start, -1)
			c.audioCodec, c.audioIDX, c.AudioTimeScale = av.PCM_ALAW, 1, 8000
			audio := rtpTCP(1, 0, bytes.Repeat([]byte{0xd5}, 160))
			(*audio)[1] = 2
			if p, ok := c.RTPDemuxer(audio); !ok || len(p) != 1 || p[0].Idx != 1 || p[0].Duration != 20*time.Millisecond || p[0].Time != 20*time.Millisecond {
				t.Fatal(p)
			}
			send(3, 1800, 0, tc.end, 40)
			send(4, 5400, 0, tc.single, 40)
			send(5, 5400, 0, tc.single, 0)
			send(3, 1800, 0, tc.single, 0) // delayed packet cannot rewind the next interval
			send(6, 9000, 0, tc.single, 40)
			send(7, 12600, 7, tc.start, -1)
			send(8, 12600, 7, tc.end, 40)
			send(1, 0, 0, tc.single, 0) // new source with an earlier origin
			send(2, 3600, 0, tc.single, 40)

			c = newTestClient(tc.codec)
			send(1, 0, 0, tc.single, 0)
			send(2, 3600, 0, tc.single, 40)
			c = newTestClient(tc.codec)
			send(65535, 0xfffff1f0, 0, tc.single, 0)
			send(0, 0, 0, tc.single, 40)
			send(1, 3600, 0, tc.single, 40)
		})
	}
}
