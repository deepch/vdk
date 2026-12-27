package rtsp

import (
	"bytes"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestH264DamagedPicture(t *testing.T) {
	for _, tc := range []struct {
		name string
		bad  []byte
		tail bool
	}{
		{"AnnexB", []byte{0, 0, 1, 0x65, 1, 0, 0, 1, 0x65}, false},
		{"STAP-A", []byte{24, 0, 2, 0x65, 1, 0, 1, 0x65}, false},
		{"AnnexB-tail", []byte{0, 0, 1, 0x65, 1, 0, 0, 1, 0x65}, true},
		{"STAP-A-tail", []byte{24, 0, 2, 0x65, 1, 0, 1, 0x65}, true},
		{"STAP-A-truncated", []byte{24, 0, 2, 0x65, 1, 0, 3, 0x65}, true},
		{"STAP-A-short-length", []byte{24, 0, 2, 0x65, 1, 0}, false},
		{"FU-A", []byte{0x7c, 0xc5}, true},
	} {
		for _, transport := range []string{"TCP", "UDP"} {
			for _, skip := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/skip=%t", tc.name, transport, skip), func(t *testing.T) {
					c := testClient()
					c.SkipErrRtpBlock = skip
					if transport == "UDP" {
						c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
					}
					var seq uint16
					check := func(ts uint32, marker bool, data, want []byte, key bool, pts time.Duration, invalid bool) {
						t.Helper()
						seq++
						pkt, ok, err := readRTPBlock(c, block(0, h264PT, marker, seq, ts, data))
						if (err != nil) != (invalid && !skip) || ok != (want != nil) || !bytes.Equal(pkt.Data, want) || pkt.IsKeyFrame != key || pkt.Time != pts {
							t.Fatalf("seq %d: got %+v ok=%t err=%v, want %x key=%t time=%v invalid=%t", seq, pkt, ok, err, want, key, pts, invalid)
						}
					}
					// The new timestamp queues this previous picture before parsing fails.
					check(100, false, pSlice, nil, false, 0, false)
					var ready []byte
					if skip {
						ready = avcc(pSlice)
					}
					check(3700, !tc.tail, tc.bad, ready, false, 0, true)
					if !skip {
						pkt, ok, _, err := c.readOne(time.Second)
						if err != nil || !ok || pkt.IsKeyFrame || !bytes.Equal(pkt.Data, avcc(pSlice)) {
							t.Fatalf("lost previous frame: %+v %v", pkt, err)
						}
					}
					f := fuA(idrSlice2, 2)
					if tc.tail {
						check(3700, false, f[0], nil, false, 0, false)
						check(3700, true, f[1], nil, false, 0, false)
						check(3700, true, idrSlice1, nil, false, 0, false)
						check(3700, true, []byte{29, 1}, nil, false, 0, true)
					}
					check(7300, false, f[0], nil, false, 0, false)
					check(7300, true, f[1], avcc(idrSlice2), true, 80*time.Millisecond, false)
					check(10900, true, pSlice, avcc(pSlice), false, 120*time.Millisecond, false)
				})
			}
		}
	}
}
