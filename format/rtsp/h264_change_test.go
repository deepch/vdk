package rtsp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"testing"
	"time"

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

// A missing marker queues B and A together. With a second track, the
// entire sequence arrives while waiting for that track's initial pair.
func TestH264ParameterReplay(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, syncAV := range []bool{false, true} {
			for _, probe := range []bool{false, true} {
				t.Run(fmt.Sprintf("UDP=%v/SyncAV=%v/probe=%v", udp, syncAV, probe), func(t *testing.T) {
					testH264ParameterReplay(t, udp, syncAV, probe)
				})
			}
		}
	}
}

func testH264ParameterReplay(t *testing.T, udp, syncAV, probe bool) {
	c := testClient()
	c.stage = stageWaitCodecData
	c.setupIdx = []int{0}
	if probe {
		c.setupIdx = []int{0, 1}
		c.streams[1] = &Stream{client: c, Sdp: c.streams[0].Sdp}
	}
	c.SyncAV = syncAV
	c.startTimeline(make([]TrackSnapshot, len(c.setupIdx)))
	c.conn = &connWithTimeout{}
	c.conn.playback.Store(&playback{blocks: make(chan []byte)})
	c.RtspTimeout = time.Second
	if udp {
		c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
		defer c.udp.close()
	}
	push := func(i int, seq uint16, marker bool, n ...[]byte) {
		b := block(i, 96, marker, seq, uint32(seq)*3600, changeSTAP(n...))
		if udp {
			c.udp.packets <- udpPacket{stream: i, data: b[4:]}
		} else {
			c.earlyBlocks = append(c.earlyBlocks, b)
		}
	}
	b := bytes.Clone(udpTestSPS)
	b[3]++
	push(0, 1, true, udpTestSPS, udpTestPPS, idrSlice2)
	push(0, 2, false, b, idrSlice1)
	push(0, 3, true, udpTestSPS, idrSlice2)
	if probe {
		push(1, 1, true, udpTestSPS, udpTestPPS, idrSlice1)
	}
	push(0, 4, true, []byte{0x68, 0xc0, 0, 0}, idrSlice1)
	push(0, 5, true, mp2tPPS, idrSlice2)
	push(0, 6, true, mp2tPPS, idrSlice1)
	check := func(sps, pps []byte) {
		t.Helper()
		streams, err := c.Streams()
		if err != nil {
			t.Fatal(err)
		}
		cd := streams[0].(h264parser.CodecData)
		if !bytes.Equal(cd.SPS(), sps) || !bytes.Equal(cd.PPS(), pps) {
			t.Fatalf("SPS %x PPS %x", cd.SPS(), cd.PPS())
		}
	}
	change := func(sps, pps []byte) {
		t.Helper()
		for range 2 {
			if _, err := c.ReadPacket(); err != ErrCodecDataChange {
				t.Fatalf("change: %v", err)
			}
		}
		next, err := c.HandleCodecDataChange()
		if err != nil {
			t.Fatal(err)
		}
		c = next
		check(sps, pps)
	}
	read := func(idx int8, n []byte, ms int) {
		t.Helper()
		pkt, err := c.ReadPacket()
		if err != nil || pkt.Idx != idx || !pkt.IsKeyFrame || !bytes.Equal(pkt.Data, avcc(n)) || idx == 0 && pkt.Time != time.Duration(ms)*time.Millisecond {
			t.Fatalf("track %d at %d ms: %+v %v", idx, ms, pkt, err)
		}
	}
	check(udpTestSPS, udpTestPPS)
	read(0, idrSlice2, 0)
	change(b, udpTestPPS)
	read(0, idrSlice1, 40)
	change(udpTestSPS, udpTestPPS)
	read(0, idrSlice2, 80)
	if probe {
		read(1, idrSlice1, 0)
	}
	read(0, idrSlice1, 120)
	change(udpTestSPS, mp2tPPS)
	read(0, idrSlice2, 160)
	read(0, idrSlice1, 200)
	if len(c.probed) != 0 || len(c.streams[0].out) != 0 {
		t.Fatal("unexpected queued picture")
	}
}
