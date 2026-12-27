package rtsp

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

func readRTPBlock(c *Client, b []byte) (av.Packet, bool, error) {
	if c.udp != nil {
		c.udp.packets <- udpPacket{stream: 0, data: b[4:]}
	} else {
		c.earlyBlocks = append(c.earlyBlocks, b)
	}
	pkt, ok, _, err := c.readOne(time.Second)
	return pkt, ok, err
}

func TestRTPPadding(t *testing.T) {
	aggregate := func(header, nalu []byte) []byte {
		return append(binary.BigEndian.AppendUint16(header, uint16(len(nalu))), nalu...)
	}
	audio := []byte{9, 8, 2}
	for _, tc := range []struct {
		name        string
		typ         av.CodecType
		pt          int
		parts, want [][]byte
	}{
		{"padding only", av.AAC, 97, [][]byte{nil}, nil},
		{"PCMA", 0, 8, [][]byte{audio}, [][]byte{audio}},
		{"PCMU", 0, 0, [][]byte{audio}, [][]byte{audio}},
		{"Opus", av.OPUS, 96, [][]byte{audio}, [][]byte{audio}},
		{"H264", av.H264, 96, [][]byte{idrSlice1}, [][]byte{avcc(idrSlice1)}},
		{"FU-A", av.H264, 96, fuA(idrSlice1, 2), [][]byte{avcc(idrSlice1)}},
		{"STAP-A", av.H264, 96, [][]byte{aggregate([]byte{24}, idrSlice1)}, [][]byte{avcc(idrSlice1)}},
		{"H265", av.H265, 96, [][]byte{h265IDR1}, [][]byte{avcc(h265IDR1)}},
		{"FU", av.H265, 96, fragmentH265(h265IDR1, 2), [][]byte{avcc(h265IDR1)}},
		{"AP", av.H265, 96, [][]byte{aggregate([]byte{48 << 1, 1}, h265IDR1)}, [][]byte{avcc(h265IDR1)}},
		{"AAC", av.AAC, 97, [][]byte{{0, 16, 0, 24, 9, 8, 2}}, [][]byte{audio}},
		{"AAC-fragments", av.AAC, 97, [][]byte{{0, 16, 0, 24, 9}, {0, 16, 0, 24, 8, 2}}, [][]byte{audio}},
		{"MP2T", 0, 33, [][]byte{muxMP2T(t)}, [][]byte{avcc(mp2tIDR), avcc(mp2tP)}},
	} {
		for _, transport := range []string{"TCP", "UDP"} {
			t.Run(tc.name+"/"+transport, func(t *testing.T) {
				c := &Client{setupMap: []int{0}, bitrate: newBitrateWindow()}
				if transport == "UDP" {
					c.udp = newUDPTransport(net.IPv4(192, 0, 2, 1))
				}
				s := &Stream{client: c, Sdp: sdp.Media{Type: tc.typ, PayloadType: tc.pt, MP2T: tc.pt == 33}}
				c.streams = []*Stream{s}
				if s.Sdp.MP2T {
					s.useMP2T()
				}
				var got [][]byte
				total := 0
				for i, p := range tc.parts {
					total += len(p)
					// One CSRC and a one-word extension. Padding resembles a further aggregated NAL.
					body := append([]byte{1, 2, 3, 4, 0, 0, 0, 1, 5, 6, 7, 8}, p...)
					body = append(body, 0, 3, 0x02, 1, 5)
					b := block(0, byte(tc.pt), i == len(tc.parts)-1, uint16(i), 100, body)
					b[4] = 0xb1
					pkt, ok, err := readRTPBlock(c, b)
					if err != nil {
						t.Fatal(err)
					}
					clear(b)
					for ; ok; pkt, ok = c.popPacket(0) {
						got = append(got, pkt.Data)
					}
				}
				if len(got) != len(tc.want) {
					t.Fatalf("got %x, want %x", got, tc.want)
				}
				for i, w := range tc.want {
					if !bytes.Equal(got[i], w) {
						t.Errorf("got %x, want %x", got[i], w)
					}
				}
				if n := bitrateSinceFirst(c, time.Second); n != int64(total*8) {
					t.Errorf("bitrate %d, want %d", n, total*8)
				}
			})
		}
	}
}

func TestRTPPayloadBounds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flags      byte
		body, want []byte
		invalid    bool
	}{
		{"CSRC", 1, []byte{1, 2, 3}, nil, true},
		{"extension header", 16, []byte{1, 2, 3}, nil, true},
		{"extension body", 16, []byte{0, 0, 0, 1, 1, 2, 3}, nil, true},
		{"padding missing", 32, nil, nil, true},
		{"padding zero", 32, []byte{1, 0}, nil, true},
		{"padding too long", 0x31, []byte{1, 2, 3, 4, 0, 0, 0, 0, 2}, nil, true},
		{"padding only", 32, []byte{9, 2}, nil, false},
		{"empty", 0, nil, nil, false},
		{"no padding", 0, []byte{9, 1}, []byte{9, 1}, false},
		{"zero extension", 16, []byte{0, 0, 0, 0, 9}, []byte{9}, false},
		{"max CSRC and padding", 0x2f, append(append(make([]byte, 60), 9), append(make([]byte, 254), 255)...), []byte{9}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient()
			c.bitrate = newBitrateWindow()
			s := c.streams[1]
			b := block(1, 8, true, 1, 0, tc.body)
			b[4] |= tc.flags
			err := s.handleRtpPacket(b[4:])
			if (err != nil) != tc.invalid {
				t.Fatalf("err=%v", err)
			}
			pkt, ok := c.popPacket(1)
			if ok != (tc.want != nil) || !bytes.Equal(pkt.Data, tc.want) {
				t.Fatalf("ok=%v data=%x", ok, pkt.Data)
			}
			if tc.want == nil && c.bitrate.open {
				t.Fatal("counted invalid or empty payload")
			}
		})
	}
}

func TestRTPPaddingErrorRecovery(t *testing.T) {
	for _, transport := range []string{"TCP", "UDP"} {
		for _, skip := range []bool{false, true} {
			name := "strict"
			if skip {
				name = "skip"
			}
			t.Run(transport+"/"+name, func(t *testing.T) {
				c := testClient()
				c.SkipErrRtpBlock = skip
				if transport == "UDP" {
					c.udp = newUDPTransport(net.IPv4(192, 0, 2, 1))
				}
				s := c.streams[0]
				s.fuStarted = true
				s.fuBuffer = []byte{1}
				s.aacPartial.data = []byte{1}
				bad := block(0, h264PT, true, 1, 100, []byte{0x65, 0})
				bad[4] |= 0x20
				if _, ok, err := readRTPBlock(c, bad); ok || (err == nil) != skip {
					t.Fatalf("ok=%v err=%v", ok, err)
				}
				if s.fuStarted || s.fuBuffer != nil || s.aacPartial.data != nil {
					t.Fatal("retained partial fragments")
				}
				pkt, ok, err := readRTPBlock(c, block(0, h264PT, true, 2, 100, idrSlice1))
				if err != nil || !ok || !bytes.Equal(pkt.Data, avcc(idrSlice1)) {
					t.Fatalf("recovery: data=%x ok=%v err=%v", pkt.Data, ok, err)
				}
			})
		}
	}
}
