package rtsp

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
	"github.com/deepch/vdk/format/ts"
	"github.com/deepch/vdk/format/ts/tsio"
)

func clockTables(t *testing.T) []byte {
	t.Helper()
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(mp2tSPS, mp2tPPS)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := ts.NewMuxer(&buf).WriteHeader([]av.CodecData{codec}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func clockAU(nalus ...[]byte) []byte {
	b := bytes.Clone(h264parser.AUDBytes[:6])
	for _, n := range nalus {
		b = append(b, 0, 0, 0, 1)
		b = append(b, n...)
	}
	return b
}

// Construct fields directly so zero is a present timestamp.
func clockPES(t *testing.T, w *tsio.TSWriter, pts, dts int64, au []byte) []byte {
	t.Helper()
	h := []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0, 0}
	stamp := func(prefix byte, v int64) {
		h = append(h, prefix|byte(v>>29)&14|1, byte(v>>22), byte(v>>14)|1, byte(v>>7), byte(v<<1)|1)
	}
	if dts >= 0 {
		h[7], h[8] = 0xc0, 10
		stamp(0x30, pts)
		stamp(0x10, dts)
	} else if pts >= 0 {
		h[7], h[8] = 0x80, 5
		stamp(0x20, pts)
	}
	var b bytes.Buffer
	if err := w.WritePackets(&b, [][]byte{h, au}, 0, false, false); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func clockClient(t *testing.T) *Client {
	c := &Client{MP2TDecodeTime: true, setupMap: []int{0}}
	st := &Stream{Sdp: sdp.Media{PayloadType: 33, MP2T: true}, client: c}
	c.streams = []*Stream{st}
	if err := st.makeCodecData(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMP2TClock(t *testing.T) {
	w := tsio.NewTSWriter(256)
	key := clockAU(mp2tSPS, mp2tPPS, mp2tIDR)
	p := clockAU(mp2tP)
	bSlice := clockAU([]byte{0x01, 0xa8, 0x04}) // first_mb_in_slice=0, slice_type=1
	b := bytes.Join([][]byte{
		clockTables(t), clockPES(t, w, 7200, 0, key),
		clockPES(t, w, 0, 3600, bSlice), clockPES(t, w, 9900, -1, p),
		clockPES(t, w, 11700, 11700, p),
	}, nil)
	out := feed(t, clockClient(t), block(0, 33, false, 1, 999, b))
	if len(out) != 3 {
		t.Fatalf("got %d packets", len(out))
	}
	for i, want := range [][2]time.Duration{{0, 80}, {40, -40}, {110, 0}} {
		if out[i].Time != want[0]*time.Millisecond || out[i].CompositionTime != want[1]*time.Millisecond {
			t.Errorf("%d: DTS %v CTS %v", i, out[i].Time, out[i].CompositionTime)
		}
	}
}

func TestMP2TClockWrapAndSlices(t *testing.T) {
	const mod = 1 << 33
	w := tsio.NewTSWriter(256)
	w.ContinuityCounter = 15
	tail := append([]byte{0x41, 0x50}, bytes.Repeat([]byte{0x55}, 410)...)
	p := clockAU(mp2tP)
	b := bytes.Join([][]byte{
		clockTables(t), clockPES(t, w, 1, mod-1, clockAU(mp2tP, tail)),
		clockPES(t, tsio.NewTSWriter(257), 999, 999, p),
		clockPES(t, w, mod-1, 1, p), clockPES(t, w, 4, 4, p),
	}, nil)
	var blocks [][]byte
	for i := 0; len(b) > 0; i++ {
		blocks = append(blocks, block(0, 33, true, uint16(65533+i), uint32(9000-i), b[:188]))
		b = b[188:]
	}
	out := feed(t, clockClient(t), blocks...)
	if len(out) != 2 || !bytes.Equal(out[0].Data, avcc(mp2tP, tail)) || out[0].CompositionTime != 22222 || out[1].Time != 22222 || out[1].CompositionTime != -22222 {
		t.Fatalf("wrap/slices: %+v", out)
	}
}

func TestMP2TClockReject(t *testing.T) {
	p := clockAU(mp2tP)
	for _, name := range []string{"two AUD", "two pictures", "continuation", "split AU", "no timestamps", "reserved", "marker", "short header", "length", "TEI", "CC", "RTP", "adaptation", "discontinuity"} {
		t.Run(name, func(t *testing.T) {
			w := tsio.NewTSWriter(256)
			au := p
			switch name {
			case "two AUD":
				au = bytes.Join([][]byte{p, p}, nil)
			case "two pictures":
				au = clockAU(mp2tP, mp2tP)
			case "continuation":
				au = clockAU([]byte{0x41, 0x50})
			case "TEI", "CC", "RTP", "adaptation", "discontinuity":
				au = append(bytes.Clone(p), bytes.Repeat([]byte{0x55}, 200)...)
			}
			bad := clockPES(t, w, 1, 1, au)
			h := 5 + int(bad[4])
			seq := uint16(2)
			switch name {
			case "split AU":
				bad = append(bad, clockPES(t, w, 1, 1, []byte{0, 0, 1, 0x41, 0x50})...)
			case "no timestamps":
				bad[h+7] = 0
			case "reserved":
				bad[h+7] = 0x40
			case "marker":
				bad[h+18] &= 0xfe
			case "short header":
				bad[h+8] = 5
			case "length":
				bad[h+5] = 90
			case "TEI":
				bad[189] |= 0x80
			case "CC":
				bad[191] ^= 1
			case "RTP":
				seq++
			case "adaptation":
				bad[192] = 255
			case "discontinuity":
				bad[193] |= 0x80
			}
			first := append(clockTables(t), bad[:188]...)
			second := bytes.Join([][]byte{bad[188:], clockPES(t, w, 8100, 7200, p), clockPES(t, w, 9000, 9000, p)}, nil)
			out := feed(t, clockClient(t), block(0, 33, false, 1, 999, first), block(0, 33, false, seq, 1, second))
			if len(out) != 1 || out[0].Time != 0 || out[0].CompositionTime != 10*time.Millisecond {
				t.Fatalf("bad recovery: %+v", out)
			}
		})
	}
}

func TestMP2TClockEpoch(t *testing.T) {
	w := tsio.NewTSWriter(256)
	p := clockAU(mp2tP)
	b := clockTables(t)
	for i, d := range []int64{10, 9010, 18010, 900000, 900900} {
		next := clockPES(t, w, d+90, d, p)
		if i == 3 {
			next[5] |= 0x80
		}
		b = append(b, next...)
	}
	out := feed(t, clockClient(t), block(0, 33, false, 1, 5, b))
	if len(out) != 3 || out[0].Time != 0 || out[1].Time != 100*time.Millisecond || out[2].Time != 0 {
		t.Fatal(out)
	}
}

func TestMP2TClockReconnectProbe(t *testing.T) {
	t.Run("default", func(t *testing.T) { testMP2TClockReconnectProbe(t, false) })
	t.Run("SyncAV", func(t *testing.T) { testMP2TClockReconnectProbe(t, true) })
}

func testMP2TClockReconnectProbe(t *testing.T, syncAV bool) {
	var sessions [][]byte
	for _, d := range []int64{1234, 999999} {
		w := tsio.NewTSWriter(256)
		p := clockAU(mp2tP)
		b := bytes.Join([][]byte{clockTables(t),
			clockPES(t, w, d+7200, d, clockAU(mp2tSPS, mp2tPPS, mp2tIDR)),
			clockPES(t, w, d+1800, d+3600, p), clockPES(t, w, d+9000, d+9000, p)}, nil)
		sessions = append(sessions, block(0, 33, false, 1, 5, b))
	}
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		reconnectMedia(c, "m=video 0 RTP/AVP 33\r\na=control:v\r\n", sessions[(n-1)%2])
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond, SyncAV: syncAV})
	r.EnableMP2TDecodeTime()
	defer r.Close()
	codecs, err := r.Streams()
	if err != nil || len(codecs) != 1 {
		t.Fatal(codecs, err)
	}
	for i, d := range []time.Duration{0, 40, 41, 81} {
		p, err := r.ReadPacket()
		want := 80 * time.Millisecond
		if i%2 == 1 {
			want = -20 * time.Millisecond
		}
		if err != nil || p.IsKeyFrame != (i%2 == 0) || p.Time != d*time.Millisecond || p.CompositionTime != want {
			t.Fatal(i, p, err)
		}
	}
}

func TestMP2TClockRemux(t *testing.T) {
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(mp2tSPS, mp2tPPS)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	mux := ts.NewMuxer(&b)
	if err := mux.WriteHeader([]av.CodecData{codec}); err != nil {
		t.Fatal(err)
	}
	w := tsio.NewTSWriter(256)
	p := clockAU(mp2tP)
	data := bytes.Join([][]byte{
		clockTables(t), clockPES(t, w, 7200, 0, clockAU(mp2tSPS, mp2tPPS, mp2tIDR)),
		clockPES(t, w, 1800, 3600, p), clockPES(t, w, 7200, 7200, p), clockPES(t, w, 10800, 10800, p),
	}, nil)
	for _, pkt := range feed(t, clockClient(t), block(0, 33, false, 1, 77, data)) {
		if err := mux.WritePacket(pkt); err != nil {
			t.Fatal(err)
		}
	}
	out := feed(t, clockClient(t), block(0, 33, false, 1, 0, b.Bytes()))
	if len(out) != 2 || out[0].CompositionTime != 80*time.Millisecond || out[1].Time != 40*time.Millisecond || out[1].CompositionTime != -20*time.Millisecond {
		t.Fatal(out)
	}
}

func TestMP2TClockSplitHeader(t *testing.T) {
	w := tsio.NewTSWriter(256)
	p := clockAU(mp2tP)
	first := clockPES(t, w, 0, -1, p)
	second := clockPES(t, w, 7200, 3600, p)
	// Move all but five header bytes to the continuation TS packet.
	data := second[5+int(second[4]):]
	part := func(start, cc byte, data []byte) []byte {
		packet := make([]byte, 188)
		copy(packet, []byte{0x47, 1 | start, 0, 0x30 | cc, byte(183 - len(data))})
		copy(packet[188-len(data):], data)
		return packet
	}
	w.ContinuityCounter++
	b := bytes.Join([][]byte{clockTables(t), first, part(0x40, 1, data[:5]), part(0, 2, data[5:]), clockPES(t, w, 9000, 9000, p)}, nil)
	c := clockClient(t)
	if err := c.streams[0].handleRtpPacket(block(0, 33, false, 1, 7, b)[4:]); err != nil {
		t.Fatal(err)
	}
	frames := c.streams[0].out
	if len(frames) != 2 || *frames[0].pes != (pesStamp{pid: 256, flags: 2}) || *frames[1].pes != (pesStamp{pid: 256, flags: 3, pts: 7200, dts: 3600}) {
		t.Fatal(frames)
	}
}

func TestMP2TClockDefault(t *testing.T) {
	w := tsio.NewTSWriter(256)
	p := clockAU(mp2tP)
	b := bytes.Join([][]byte{clockTables(t), clockPES(t, w, 7200, 0, p), clockPES(t, w, 0, 3600, p), clockPES(t, w, 9900, -1, p)}, nil)
	c := &Client{setupMap: []int{0}}
	st := &Stream{Sdp: sdp.Media{PayloadType: 33, MP2T: true}, client: c}
	c.streams = []*Stream{st}
	if err := st.makeCodecData(); err != nil {
		t.Fatal(err)
	}
	out := feed(t, c, block(0, 33, false, 1, 0, b))
	if len(out) != 2 || out[1].Time != -80*time.Millisecond || out[0].CompositionTime != 0 || out[1].CompositionTime != 0 {
		t.Fatal(out)
	}
}

func TestMP2TClockPadding(t *testing.T) {
	for _, transport := range []string{"TCP", "UDP"} {
		for _, tc := range []struct {
			name       string
			first, pad uint16
			want       int
		}{
			{"continuous", 1, 2, 2},
			{"wrap", 65535, 0, 2},
			{"gap", 1, 3, 1},
			{"invalid", 1, 2, 1},
			{"SSRC", 1, 2, 0},
		} {
			t.Run(transport+"/"+tc.name, func(t *testing.T) {
				c := clockClient(t)
				c.bitrate = newBitrateWindow()
				if transport == "UDP" {
					c.udp = newUDPTransport(net.IPv4(192, 0, 2, 1))
				}
				w := tsio.NewTSWriter(256)
				p := clockAU(mp2tP)
				first := append(clockTables(t), clockPES(t, w, 900, 0, p)...)
				if _, ok, err := readRTPBlock(c, block(0, 33, false, tc.first, 0, first)); err != nil || ok {
					t.Fatal(ok, err)
				}
				pad := block(0, 33, false, tc.pad, 0, []byte{0, 2})
				pad[4] |= 0x20
				if tc.name == "invalid" {
					pad[len(pad)-1] = 3
				}
				if tc.name == "SSRC" {
					pad[15] = 1
				}
				if _, ok, err := readRTPBlock(c, pad); ok || (err != nil) != (tc.name == "invalid") {
					t.Fatal(ok, err)
				}
				if n := bitrateSinceFirst(c, time.Second); n != int64(len(first)*8) {
					t.Fatalf("bitrate %d", n)
				}
				// A source switch needs fresh tables, even if the old SSRC returns.
				next := append(clockPES(t, w, 3600, 3600, p), clockPES(t, w, 7200, 7200, p)...)
				pkt, ok, err := readRTPBlock(c, block(0, 33, false, tc.pad+1, 0, next))
				if err != nil {
					t.Fatal(err)
				}
				var out []av.Packet
				for ; ok; pkt, ok = c.popPacket(0) {
					out = append(out, pkt)
				}
				if len(out) != tc.want {
					t.Fatalf("got %d AUs, want %d", len(out), tc.want)
				}
				if tc.want == 2 && (out[0].CompositionTime != 10*time.Millisecond || out[1].Time != 40*time.Millisecond) {
					t.Fatal(out)
				}
			})
		}
	}
}

// A PES packet must occupy its own replay slot so the next RTP anchor
// cannot overwrite its DTS or signed composition offset.
func TestTimelineMP2TClockReplay(t *testing.T) {
	w := tsio.NewTSWriter(256)
	first := append(clockTables(t), clockPES(t, w, 7200, 0, clockAU(mp2tSPS, mp2tPPS, mp2tIDR))...)
	p := clockAU(mp2tP)
	next := append(clockPES(t, w, 1800, 3600, p), clockPES(t, w, 9000, 9000, p)...)
	pad := block(2, 33, false, 0, 123, []byte{0, 2})
	pad[4] |= 0x20
	data := bytes.Join([][]byte{
		block(2, 33, false, 65535, 123, first), pad, block(2, 33, false, 1, 999, next),
		block(1, 8, true, 1, 4000, []byte{1}),
		// Keep probing until both PES frames and the audio packet are queued.
		block(0, 96, false, 1, 0, udpTestSPS), block(0, 96, false, 2, 0, udpTestPPS),
		block(0, 96, true, 3, 0, idrSlice1),
	}, nil)
	c := probeClient(t, data)
	c.SyncAV, c.MP2TDecodeTime = true, true
	st := &Stream{Sdp: sdp.Media{PayloadType: 33, MP2T: true}, client: c}
	if err := st.makeCodecData(); err != nil {
		t.Fatal(err)
	}
	c.streams = append(c.streams, st)
	c.setupIdx = []int{0, 1, 2}
	c.setupMap = []int{0, 1, 2}
	c.startTimeline([]TrackSnapshot{{}, {HasRTPTime: true}, {HasRTPTime: true, RTPTime: 99999}})
	if _, err := c.Streams(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		idx         int8
		dts, offset time.Duration
	}{{2, 0, 80}, {2, 40, -20}, {1, 500, 0}} {
		pkt, err := c.ReadPacket()
		if err != nil || pkt.Idx != want.idx || pkt.Time != want.dts*time.Millisecond || pkt.CompositionTime != want.offset*time.Millisecond {
			t.Fatal(i, pkt, err)
		}
	}
}
