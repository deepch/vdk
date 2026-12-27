package rtspv2

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/deepch/vdk/av"
)

func TestH264FUASource(t *testing.T) {
	for _, a := range []uint32{0, 0xdeadbeef} {
		t.Run(fmt.Sprintf("from-%x", a), func(t *testing.T) {
			b := a ^ 0xdeadbeef
			c := newTestClient(av.H264)
			send := func(id uint32, seq uint16, ts uint32, payload []byte, want []byte) {
				t.Helper()
				p := rtpTCP(seq, ts, payload)
				binary.BigEndian.PutUint32((*p)[12:], id)
				if payload[1]&0x40 != 0 {
					(*p)[5] |= 0x80
				}
				got, ok := c.RTPDemuxer(p)
				if want == nil {
					if ok || len(got) != 0 {
						t.Fatalf("seq %d: unexpected output %+v", seq, got)
					}
					return
				}
				data := binary.BigEndian.AppendUint32(nil, uint32(len(want)))
				data = append(data, want...)
				if !ok || len(got) != 1 || !got[0].IsKeyFrame || !bytes.Equal(got[0].Data, data) {
					t.Fatalf("seq %d: want %x, got %+v", seq, data, got)
				}
			}
			source := func(want uint32) {
				t.Helper()
				if got, ok := c.SSRC(0); !ok || got != want {
					t.Fatalf("SSRC %x,%v want %x", got, ok, want)
				}
			}
			start := []byte{0x7c, 0x85, 10}
			middle := []byte{0x7c, 0x05, 11}
			end := []byte{0x7c, 0x45, 12}
			// Foreign tails and middle fragments cannot steal the pending NAL.
			send(a, 1, 0, start, nil)
			send(b, 2, 0, end, nil)
			source(a)
			send(b, 2, 0, middle, nil)
			source(a)
			send(a, 2, 0, middle, nil)
			send(a, 3, 0, end, []byte{0x65, 10, 11, 12})
			// A new start replaces A even at the same timestamp and sequence.
			send(a, 4, 9000, start, nil)
			send(b, 4, 9000, []byte{0x7c, 0x85, 20}, nil)
			source(b)
			send(a, 5, 9000, end, nil)
			source(b)
			send(b, 5, 9000, end, []byte{0x65, 20, 12})
			// A complete NAL also interrupts the old assembly.
			send(b, 6, 9000, start, nil)
			send(a, 7, 9000, []byte{0x65, 30}, []byte{0x65, 30})
			send(b, 7, 9000, end, nil)
			source(a)
		})
	}
}

func TestH264FUAGapRecovery(t *testing.T) {
	c := newTestClient(av.H264)
	send := func(seq uint16, ts uint32, h byte) []*av.Packet {
		p, _ := c.RTPDemuxer(rtpTCP(seq, ts, []byte{0x7c, h, byte(seq)}))
		return p
	}
	for _, p := range [][]*av.Packet{
		send(1, 1, 0x85), send(3, 1, 0x45), send(2, 1, 0x45),
		send(4, 2, 0x85), send(5, 3, 0x45),
		send(6, 4, 0x85), send(8, 4, 0x05), send(9, 4, 0x45),
		send(65535, 5, 0x85),
	} {
		if len(p) != 0 {
			t.Fatalf("incomplete NAL %x", p[0].Data)
		}
	}
	if p := send(0, 5, 0x45); len(p) != 1 || !bytes.Equal(p[0].Data, []byte{0, 0, 0, 3, 0x65, 255, 0}) {
		t.Fatalf("recovery %+v", p)
	}
}
