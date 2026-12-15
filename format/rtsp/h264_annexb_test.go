package rtsp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestH264AnnexB(t *testing.T) {
	// 00 00 01 65 also looks like an AVCC length of 357 bytes.
	large := append([]byte{0x65}, bytes.Repeat([]byte{0x88}, 357)...)
	for _, tc := range []struct {
		name          string
		payload, want []byte
	}{
		{"three", append([]byte{0, 0, 1}, idrSlice1...), avcc(idrSlice1)},
		{"mixed", bytes.Join([][]byte{{0, 0, 1}, idrSlice1, {0, 0, 0, 1, 30}, {0, 0, 1}, idrSlice2}, nil), avcc(idrSlice1, idrSlice2)},
		{"four", bytes.Join([][]byte{{0, 0, 0, 1}, idrSlice1, {0, 0, 1}, idrSlice2}, nil), avcc(idrSlice1, idrSlice2)},
		{"AVCC collision", append([]byte{0, 0, 1}, large...), avcc(large)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := feed(t, testClient(), block(0, h264PT, true, 1, 100, tc.payload))
			if len(got) != 1 || !got[0].IsKeyFrame || !bytes.Equal(got[0].Data, tc.want) {
				t.Fatalf("got %+v, want keyframe %x", got, tc.want)
			}
		})
	}
}

func TestH264ReservedNAL(t *testing.T) {
	for _, transport := range []string{"TCP", "UDP"} {
		for _, pad := range []bool{false, true} {
			for _, typ := range []byte{0, 30, 31} {
				t.Run(fmt.Sprintf("%s/padding=%t/type=%d", transport, pad, typ), func(t *testing.T) {
					c := testClient()
					if transport == "UDP" {
						c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
					}
					var seq uint16
					check := func(ts uint32, marker bool, payload, want []byte, key bool, pts time.Duration) {
						t.Helper()
						seq++
						if pad {
							payload = append(bytes.Clone(payload), 0, 0, 1, 0x65, 5)
						}
						b := block(0, h264PT, marker, seq, ts, payload)
						if pad {
							b[4] |= 0x20
						}
						pkt, ok, err := readRTPBlock(c, b)
						if err != nil || ok != (want != nil) || !bytes.Equal(pkt.Data, want) || pkt.IsKeyFrame != key || pkt.Time != pts {
							t.Fatalf("seq %d: got %+v ok=%t err=%v, want %x key=%t time=%v", seq, pkt, ok, err, want, key, pts)
						}
					}
					check(100, false, idrSlice1, nil, false, 0)
					check(100, true, []byte{typ}, avcc(idrSlice1), true, 0)
					f := fuA(idrSlice2, 2)
					check(3700, false, f[0], nil, false, 0)
					check(3700, false, []byte{0x60 | typ, 1}, nil, false, 0)
					check(3700, true, f[1], nil, false, 0)
					// A reserved NAL inside STAP-A must not hide the next slice.
					stap := []byte{24, 0, 1, typ}
					stap = binary.BigEndian.AppendUint16(stap, uint16(len(idrSlice1)))
					check(7300, false, append(stap, idrSlice1...), nil, false, 0)
					check(7300, false, f[0], nil, false, 0)
					check(7300, true, f[1], avcc(idrSlice1, idrSlice2), true, 80*time.Millisecond)
					check(10900, true, append([]byte{0, 0, 1}, pSlice...), avcc(pSlice), false, 120*time.Millisecond)
					for _, bad := range [][]byte{{0x65}, {29, 1}} {
						if _, _, err := readRTPBlock(c, block(0, h264PT, true, seq+1, 14500, bad)); err == nil {
							t.Errorf("accepted %x in strict mode", bad)
						}
					}
				})
			}
		}
	}
}
