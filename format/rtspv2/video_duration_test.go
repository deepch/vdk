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
			t.Run("repeated original FU", func(t *testing.T) {
				middle := bytes.Clone(tc.start)
				middle[len(middle)-2] &^= 0x80
				fu := func(first uint16, ts uint32, ms int) {
					t.Helper()
					send(first, ts, 0, tc.start, -1)
					send(first+1, ts, 0, middle, -1)
					send(first+2, ts, 0, tc.end, ms)
				}
				for _, origin := range []uint32{189000, 900009000} {
					c = newTestClient(tc.codec)
					fu(65534, origin, 0) // ends at sequence zero
					fu(65434, 9000, 0)
					fu(65437, 12600, 40)
					fu(65534, origin, 0)
					fu(65440, 16200, 40) // earlier clock survived
					fu(65534, origin, 0)
					fu(1, origin+3600, 40)
				}
			})
			for _, id := range []uint32{0, 7} {
				for _, fragmented := range []bool{false, true} {
					c = newTestClient(tc.codec)
					var seq uint16
					frame := func(source, ts uint32, ms int) {
						t.Helper()
						seq++
						if fragmented {
							send(seq, ts, source, tc.start, -1)
							seq++
							send(seq, ts, source, tc.end, ms)
						} else {
							send(seq, ts, source, tc.single, ms)
						}
					}
					stride := uint16(1)
					if fragmented {
						stride = 2
					}
					for _, mode := range []string{"duplicate", "rate", "loss"} {
						c = newTestClient(tc.codec)
						seq = 99
						frame(id, 6000, 0)
						frame(id, 0, 0)
						frame(id, 3600, 40)
						switch mode {
						case "duplicate":
							seq -= stride
							frame(id, 3600, 0)
							frame(id, 7200, 40)
						case "rate":
							frame(id, 14400, 120)
						case "loss":
							seq += stride
							frame(id, 10800, 80)
						}
					}
					for _, origin := range []uint32{189000, 900009000} {
						c = newTestClient(tc.codec)
						seq = 99
						frame(id, origin, 0)
						seq = 99 - 50*stride
						frame(id, 9000, 0)
						frame(id, 12600, 40)
						seq = 99
						frame(id, origin, 0)
						frame(id, origin+3600, 40)

						// Two isolated late frames do not establish a clock.
						c = newTestClient(tc.codec)
						seq = 99
						frame(id, origin, 0)
						seq = 49
						frame(id, 9000, 0)
						seq = 99 - stride
						frame(id, origin-3600, 0)
						seq = 99 + stride
						frame(id, origin+3600, 40)

						// Both a reordered burst and a restart can reset sequence
						// numbers. Keep the original clock across sequence wrap.
						c = newTestClient(tc.codec)
						seq = 65533
						frame(id, origin, 0)
						seq = 65433
						frame(id, 9000, 0)
						frame(id, 12600, 40)
						frame(id, 16200, 40)
						seq = 65535
						frame(id, origin+3600, 40)

						for _, resetSeq := range []bool{false, true} {
							c = newTestClient(tc.codec)
							seq = 100
							frame(id, origin, 0)
							if resetSeq {
								seq = 65534 // FU starts at 65535 and ends at 0
							}
							frame(id, 0, 0)
							frame(id, 180000, 2000)
							frame(id, 360000, 2000)
							frame(id, 540000, 2000)
						}
					}

					c = newTestClient(tc.codec)
					seq = 100
					frame(id, 360000, 0)
					seq = 10
					frame(id, 0, 0)
					frame(id, 90000, 1000)
					seq = 102
					frame(id, 540000, 2000)

					c = newTestClient(tc.codec)
					frame(id, 9000, 0)
					frame(id^7, 900009000, 0)
					frame(id^7, 900012600, 40)
					frame(id, 9000, 0)
					frame(id, 12600, 40)

					c = newTestClient(tc.codec)
					frame(id, 900009000, 0)
					frame(id, 9000, 0) // isolated late frame
					frame(id, 900012600, 40)
					frame(id, 12600, 0) // previous candidate was cleared
					frame(id, 12600, 0)
					frame(id, 16200, 40)
					frame(id, 19800, 40)

					c = newTestClient(tc.codec)
					frame(id, 900009000, 0)
					frame(id, 9000, 0)
					frame(id, 12600, 40)
					c = newTestClient(tc.codec)
					frame(id, 900009000, 0)
					frame(id, 0, 0)
					frame(id, 3600, 40)

					c = newTestClient(tc.codec)
					frame(id, 0xfffff8f8, 0)
					frame(id, 1800, 40)
					frame(id, 0xfffff8f8, 0)
					frame(id, 5400, 40)
				}
			}
			c = newTestClient(tc.codec)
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
