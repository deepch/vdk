package rtsp

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"

	"github.com/deepch/vdk/codec/h264parser"
)

func changeSTAP(nalus ...[]byte) []byte {
	b := []byte{0x78}
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint16(b, uint16(len(n)))
		b = append(b, n...)
	}
	return b
}

func TestH264ParameterChange(t *testing.T) {
	sps := bytes.Clone(udpTestSPS)
	sps[3]++
	pps := bytes.Clone(udpTestPPS)
	pps[1] ^= 0x10 // bottom_field_pic_order_in_frame_present_flag
	for _, mode := range []struct {
		name      string
		sync, udp bool
	}{
		{"TCP", false, false}, {"UDP", false, true}, {"TCP/SyncAV", true, false}, {"UDP/SyncAV", true, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for _, tc := range []struct {
				name         string
				s, p         []byte
				stap, change bool
			}{
				{"SPS", sps, udpTestPPS, false, true}, {"PPS", udpTestSPS, pps, false, true},
				{"STAP-SPS", sps, udpTestPPS, true, true}, {"STAP-PPS", udpTestSPS, pps, true, true},
				{"both", sps, pps, false, true}, {"repeat", udpTestSPS, udpTestPPS, true, false},
				{"short SPS", []byte{0x67, 1}, udpTestPPS, true, false},
				{"broken SPS", []byte{0x67, 1, 2, 3, 4}, udpTestPPS, true, false},
				{"short PPS", udpTestSPS, []byte{0x68, 1}, true, false},
				{"wrong SPS reference", udpTestSPS, []byte{0x68, 0xa0, 1, 2, 3}, true, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					c := testClient()
					if mode.sync {
						c = timelineClient()
					}
					c.stage = stageCodecDataDone
					c.setupIdx = []int{0}
					c.SkipErrRtpBlock = true
					if mode.udp {
						c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
						defer c.udp.close()
					}
					s := c.streams[0]
					s.Sdp.SpropParameterSets = [][]byte{udpTestSPS, udpTestPPS}
					if err := s.makeCodecData(); err != nil {
						t.Fatal(err)
					}
					seq := uint16(0)
					send := func(n []byte, want error) {
						t.Helper()
						seq++
						b := block(0, 96, true, seq, 100, n)
						pkt, ok, err := readRTPBlock(c, b)
						clear(b)
						if err != want || ok != (want == nil && n[0] == 0x78) {
							t.Fatalf("seq %d: ok=%v err=%v", seq, ok, err)
						}
						if ok && !bytes.Equal(pkt.Data, avcc(idrSlice1)) {
							t.Fatal(pkt)
						}
					}
					var want error
					if tc.change {
						want = ErrCodecDataChange
					}
					if tc.stap {
						send(changeSTAP(tc.s, tc.p, idrSlice1), want)
					} else {
						send(tc.s, nil)
						send(tc.p, nil)
						send(idrSlice1, want)
					}
					if tc.change {
						if _, err := c.ReadPacket(); err != want {
							t.Fatal(err)
						}
						next, err := c.HandleCodecDataChange()
						if err != nil {
							t.Fatal(err)
						}
						c = next
						pkt, err := c.ReadPacket()
						if err != nil || !pkt.IsKeyFrame || !bytes.Equal(pkt.Data, avcc(idrSlice1)) {
							t.Fatal(pkt, err)
						}
					}
					streams, err := c.Streams()
					if err != nil {
						t.Fatal(err)
					}
					cd := streams[0].(h264parser.CodecData)
					a, b := udpTestSPS, udpTestPPS
					if tc.change {
						a, b = tc.s, tc.p
					}
					if !bytes.Equal(cd.SPS(), a) || !bytes.Equal(cd.PPS(), b) {
						t.Fatalf("got %x %x", cd.SPS(), cd.PPS())
					}
					send(changeSTAP(a, b, idrSlice1), nil)
				})
			}
		})
	}
}

func TestH264ParameterSource(t *testing.T) {
	for _, c := range []*Client{testClient(), timelineClient()} {
		s := c.streams[0]
		feed(t, c, block(0, 96, false, 1, 0, udpTestSPS))
		if s.CodecData != nil {
			t.Fatal("incomplete pair")
		}
		feed(t, c, block(0, 96, false, 2, 0, udpTestPPS))
		if s.CodecData == nil {
			t.Fatal("missing initial pair")
		}
		x := bytes.Clone(udpTestSPS)
		x[3]++
		feed(t, c, block(0, 96, false, 3, 0, x))
		b := block(0, 96, true, 4, 0, idrSlice1)
		b[15] = 1
		if p := feed(t, c, b); len(p) != 1 {
			t.Fatal(p)
		}
		b = block(0, 96, true, 5, 1, changeSTAP(x, idrSlice1))
		b[15] = 1
		if _, _, err := c.handleBlock(b); err != ErrCodecDataChange {
			t.Fatal(err)
		}
	}
}

func TestH264ParameterQueuedPictures(t *testing.T) {
	for _, c := range []*Client{testClient(), timelineClient()} {
		c.stage = stageCodecDataDone
		x := bytes.Clone(udpTestSPS)
		x[3]++
		feed(t, c, block(0, 96, false, 1, 1, changeSTAP(udpTestSPS, udpTestPPS)))
		// A truncated aggregate must not leave new parameters behind.
		bad := append(changeSTAP(x), 0)
		if _, _, err := c.handleBlock(block(0, 96, true, 2, 2, bad)); err == nil {
			t.Fatal("accepted truncated STAP-A")
		}
		feed(t, c, block(0, 96, true, 3, 3, idrSlice1))
		// Missing marker: the next packet completes both pictures.
		feed(t, c, block(0, 96, false, 4, 4, changeSTAP(x, idrSlice1)))
		if _, _, err := c.handleBlock(block(0, 96, true, 5, 5, idrSlice2)); err != ErrCodecDataChange {
			t.Fatal(err)
		}
		next, err := c.HandleCodecDataChange()
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range [][]byte{idrSlice1, idrSlice2} {
			pkt, err := next.ReadPacket()
			if err != nil || !bytes.Equal(pkt.Data, avcc(n)) {
				t.Fatal(pkt, err)
			}
		}
	}
}

func TestH264ParameterIncompleteSource(t *testing.T) {
	for _, c := range []*Client{testClient(), timelineClient()} {
		feed(t, c, block(0, 96, false, 1, 1, udpTestSPS))
		b := block(0, 96, false, 2, 1, udpTestPPS)
		b[15] = 1
		feed(t, c, b)
		if c.streams[0].CodecData != nil {
			t.Fatal("mixed parameter sets from two sources")
		}
		b = block(0, 96, false, 3, 1, udpTestSPS)
		b[15] = 1
		feed(t, c, b)
		if c.streams[0].CodecData == nil {
			t.Fatal("missing complete pair")
		}
	}
}
