package rtsp

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

const (
	h264PT = 96
	pcmaPT = 8
)

func testClient() *Client {
	c := &Client{setupMap: []int{0, 1}}
	c.streams = []*Stream{
		{Sdp: sdp.Media{Type: av.H264, PayloadType: h264PT, TimeScale: 90000}, client: c},
		{Sdp: sdp.Media{PayloadType: pcmaPT, TimeScale: 8000}, CodecData: codec.NewPCMAlawCodecData(), client: c},
	}
	return c
}

// block builds an interleaved RTP block for stream i.
func block(i int, pt byte, marker bool, seq uint16, ts uint32, payload []byte) []byte {
	rtp := make([]byte, 12, 12+len(payload))
	rtp[0] = 0x80
	rtp[1] = pt
	if marker {
		rtp[1] |= 0x80
	}
	binary.BigEndian.PutUint16(rtp[2:], seq)
	binary.BigEndian.PutUint32(rtp[4:], ts)
	rtp = append(rtp, payload...)
	b := []byte{'$', byte(2 * i), byte(len(rtp) >> 8), byte(len(rtp))}
	return append(b, rtp...)
}

// feed runs blocks through the client and collects the packets.
func feed(t *testing.T, c *Client, blocks ...[]byte) []av.Packet {
	t.Helper()
	var out []av.Packet
	for _, b := range blocks {
		buf := append([]byte(nil), b...)
		pkt, ok, err := c.handleBlock(buf)
		if err != nil {
			t.Fatal(err)
		}
		// The client reuses its read buffer.
		for i := range buf {
			buf[i] = 0xee
		}
		if ok {
			out = append(out, pkt)
		}
		for i := range c.streams {
			for {
				p, ok := c.popPacket(i)
				if !ok {
					break
				}
				out = append(out, p)
			}
		}
	}
	return out
}

func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return b
}

var (
	idrSlice1 = []byte{0x65, 0x88, 0x80, 1, 2, 3}
	idrSlice2 = []byte{0x65, 0x88, 0x00, 4, 5, 6}
	pSlice    = []byte{0x41, 0x9a, 0x80, 7, 8}
)

func fuA(nalu []byte, parts int) [][]byte {
	ind := nalu[0]&0xe0 | 28
	data := nalu[1:]
	step := (len(data) + parts - 1) / parts
	var out [][]byte
	for i := 0; i < len(data); i += step {
		end := min(i+step, len(data))
		hdr := nalu[0] & 0x1f
		if i == 0 {
			hdr |= 0x80
		}
		if end == len(data) {
			hdr |= 0x40
		}
		out = append(out, append([]byte{ind, hdr}, data[i:end]...))
	}
	return out
}

func TestMultiSliceIsOneAccessUnit(t *testing.T) {
	c := testClient()
	frags := fuA(idrSlice2, 2)
	pkts := feed(t, c,
		block(0, h264PT, false, 1, 1000, idrSlice1),
		block(0, h264PT, false, 2, 1000, frags[0]),
		block(0, h264PT, true, 3, 1000, frags[1]),
		block(0, h264PT, true, 4, 4600, pSlice),
	)
	if len(pkts) != 2 {
		t.Fatalf("got %d packets, want 2", len(pkts))
	}
	if !pkts[0].IsKeyFrame || !bytes.Equal(pkts[0].Data, avcc(idrSlice1, idrSlice2)) {
		t.Fatalf("access unit: key=%v data=%x", pkts[0].IsKeyFrame, pkts[0].Data)
	}
	if pkts[1].IsKeyFrame || !bytes.Equal(pkts[1].Data, avcc(pSlice)) {
		t.Fatalf("p frame: key=%v data=%x", pkts[1].IsKeyFrame, pkts[1].Data)
	}
	if pkts[0].Time != 0 || pkts[1].Time != 40*time.Millisecond {
		t.Fatalf("times %v %v", pkts[0].Time, pkts[1].Time)
	}
}

func TestSTAPAKeepsAllSlices(t *testing.T) {
	c := testClient()
	stap := []byte{24}
	for _, n := range [][]byte{idrSlice1, idrSlice2} {
		stap = binary.BigEndian.AppendUint16(stap, uint16(len(n)))
		stap = append(stap, n...)
	}
	pkts := feed(t, c, block(0, h264PT, true, 1, 0, stap))
	if len(pkts) != 1 || !bytes.Equal(pkts[0].Data, avcc(idrSlice1, idrSlice2)) {
		t.Fatalf("got %d packets: %+v", len(pkts), pkts)
	}
}

func TestMissingMarkerFlushesOnNextTimestamp(t *testing.T) {
	c := testClient()
	pkts := feed(t, c,
		block(0, h264PT, false, 1, 0, idrSlice1), // marker lost
		block(0, h264PT, true, 2, 3600, pSlice),
	)
	if len(pkts) != 2 || !pkts[0].IsKeyFrame || pkts[1].Time != 40*time.Millisecond {
		t.Fatalf("got %+v", pkts)
	}
}

func TestTimestampWrapAndBFrames(t *testing.T) {
	c := testClient()
	start := uint32(0xffffffff - 3600 + 1)
	pkts := feed(t, c,
		block(0, h264PT, true, 1, start, pSlice),
		block(0, h264PT, true, 2, start+3600, pSlice), // wraps to 0
		block(0, h264PT, true, 3, start+7200, pSlice),
		block(0, h264PT, true, 4, start+3600*1.5, pSlice), // B-frame, earlier
	)
	want := []time.Duration{0, 40 * time.Millisecond, 80 * time.Millisecond, 60 * time.Millisecond}
	for i, p := range pkts {
		if p.Time != want[i] {
			t.Fatalf("packet %d: time %v, want %v", i, p.Time, want[i])
		}
	}
}

func TestLongSessionTime(t *testing.T) {
	c := testClient()
	s := c.streams[0]
	s.time(0)
	var got time.Duration
	// 40 hours in 1-hour steps (each within the int32 delta range).
	for h := uint32(1); h <= 40; h++ {
		got = s.time(h * 3600 * 90000)
	}
	if got != 40*time.Hour {
		t.Fatalf("time after 40h = %v", got)
	}
}

func TestLostFUEndDoesNotLeak(t *testing.T) {
	c := testClient()
	frags := fuA(idrSlice2, 2)
	pkts := feed(t, c,
		block(0, h264PT, false, 1, 0, frags[0]), // end fragment lost
		block(0, h264PT, true, 3, 3600, pSlice),
	)
	if len(pkts) != 1 || !bytes.Equal(pkts[0].Data, avcc(pSlice)) {
		t.Fatalf("got %+v", pkts)
	}
}

func TestAudioPassesThrough(t *testing.T) {
	c := testClient()
	pkts := feed(t, c,
		block(1, pcmaPT, true, 1, 160, make([]byte, 160)),
		block(1, pcmaPT, true, 2, 320, bytes.Repeat([]byte{1}, 160)),
	)
	if len(pkts) != 2 || pkts[1].Idx != 1 || pkts[1].Time != 20*time.Millisecond || pkts[1].Data[0] != 1 {
		t.Fatalf("got %+v", pkts)
	}
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

var (
	h265VPSNal = mustHex("40010c01ffff01600000030090000003000003005dba0240")
	h265SPSNal = mustHex("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	h265PPSNal = mustHex("4401c172b44240")
	h265IDR1   = []byte{0x26, 0x01, 0xaf, 1, 2, 3} // IDR_W_RADL (19), first segment
	h265IDR2   = []byte{0x26, 0x01, 0x40, 4, 5, 6, 7, 8}
	h265Trail  = []byte{0x02, 0x01, 0xd0, 9, 9} // TRAIL_R (1)
)

func h265Client(t *testing.T, withSprop bool) *Client {
	t.Helper()
	c := &Client{setupMap: []int{0}}
	media := sdp.Media{Type: av.H265, PayloadType: h264PT, TimeScale: 90000}
	if withSprop {
		media.SpropVPS, media.SpropSPS, media.SpropPPS = h265VPSNal, h265SPSNal, h265PPSNal
	}
	s := &Stream{Sdp: media, client: c}
	s.makeCodecData()
	c.streams = []*Stream{s}
	return c
}

// fragmentH265 splits a NAL unit into RFC 7798 fragmentation units.
func fragmentH265(nalu []byte, parts int) [][]byte {
	hdr := []byte{nalu[0]&0x81 | 49<<1, nalu[1]}
	typ := nalu[0] >> 1 & 0x3f
	data := nalu[2:]
	step := (len(data) + parts - 1) / parts
	var out [][]byte
	for i := 0; i < len(data); i += step {
		end := min(i+step, len(data))
		fu := typ
		if i == 0 {
			fu |= 0x80
		}
		if end == len(data) {
			fu |= 0x40
		}
		out = append(out, append(append(append([]byte(nil), hdr...), fu), data[i:end]...))
	}
	return out
}

func TestH265CodecFromSDP(t *testing.T) {
	c := h265Client(t, true)
	if c.streams[0].CodecData == nil || c.streams[0].CodecData.Type() != av.H265 {
		t.Fatalf("codec = %v", c.streams[0].CodecData)
	}
}

func TestH265CodecFromInBand(t *testing.T) {
	c := h265Client(t, false)
	if c.streams[0].CodecData != nil {
		t.Fatal("codec without parameter sets")
	}
	ap := []byte{48 << 1, 1}
	for _, n := range [][]byte{h265VPSNal, h265SPSNal, h265PPSNal} {
		ap = binary.BigEndian.AppendUint16(ap, uint16(len(n)))
		ap = append(ap, n...)
	}
	feed(t, c, block(0, h264PT, false, 1, 0, ap))
	if c.streams[0].CodecData == nil {
		t.Fatal("codec not built from in-band VPS/SPS/PPS")
	}
}

func TestH265AccessUnits(t *testing.T) {
	c := h265Client(t, true)
	frags := fragmentH265(h265IDR2, 3)
	pkts := feed(t, c,
		block(0, h264PT, false, 1, 1000, h265IDR1),
		block(0, h264PT, false, 2, 1000, frags[0]),
		block(0, h264PT, false, 3, 1000, frags[1]),
		block(0, h264PT, true, 4, 1000, frags[2]),
		block(0, h264PT, true, 5, 4600, h265Trail),
	)
	if len(pkts) != 2 {
		t.Fatalf("got %d packets, want 2", len(pkts))
	}
	if !pkts[0].IsKeyFrame || !bytes.Equal(pkts[0].Data, avcc(h265IDR1, h265IDR2)) {
		t.Fatalf("IDR access unit: key=%v %x", pkts[0].IsKeyFrame, pkts[0].Data)
	}
	if pkts[1].IsKeyFrame || !bytes.Equal(pkts[1].Data, avcc(h265Trail)) || pkts[1].Time != 40*time.Millisecond {
		t.Fatalf("trail: %+v", pkts[1])
	}
}

func TestSetupSkipsUnsupportedAndDisabledAudio(t *testing.T) {
	c := &Client{DisableAudio: true}
	c.streams = []*Stream{
		{Sdp: sdp.Media{Type: av.H264, PayloadType: 96}},
		{Sdp: sdp.Media{PayloadType: 8}},      // PCMA, audio disabled
		{Sdp: sdp.Media{}, unsupported: true}, // e.g. an ONVIF metadata track
		{Sdp: sdp.Media{Type: av.H265}},       // video, even with PayloadType 0
	}
	idx := c.setupIndexes()
	if len(idx) != 2 || idx[0] != 0 || idx[1] != 3 {
		t.Fatalf("set up %v, want only the video streams", idx)
	}
}
