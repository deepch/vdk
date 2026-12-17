package rtsp

import (
	"bytes"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
	"github.com/deepch/vdk/format/ts"
)

var (
	mp2tSPS = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0c, 0x83, 0xc6, 0x0c, 0xa8}
	mp2tPPS = []byte{0x68, 0xce, 0x0f, 0xc8}
	mp2tIDR = []byte{0x65, 0x88, 0x84, 0x21, 0xa0, 0x33, 0x10}
	mp2tP   = []byte{0x41, 0x9a, 0x02, 0x04, 0x11}
)

func TestSDPMP2T(t *testing.T) {
	_, medias := sdp.Parse("v=0\r\nm=video 0 RTP/AVP 33\r\na=control:track1\r\n" +
		"m=video 0 RTP/AVP 96\r\na=rtpmap:96 MP2T/90000\r\n" +
		"m=video 0 RTP/AVP 97\r\na=rtpmap:97 H264/90000\r\n")
	if len(medias) != 3 || !medias[0].MP2T || !medias[1].MP2T || medias[2].MP2T {
		t.Fatalf("MP2T flags: %+v", medias)
	}
}

func muxMP2T(t *testing.T) []byte {
	t.Helper()
	h264, err := h264parser.NewCodecDataFromSPSAndPPS(mp2tSPS, mp2tPPS)
	if err != nil {
		t.Fatal(err)
	}
	aac, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 4, ChannelConfig: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	m := ts.NewMuxer(&buf)
	if err = m.WriteHeader([]av.CodecData{h264, aac}); err != nil {
		t.Fatal(err)
	}
	frames := []av.Packet{
		{Idx: 0, IsKeyFrame: true, Data: avcc(mp2tIDR), Time: 0},
		{Idx: 1, Data: []byte{1, 2, 3}, Time: 0},
		{Idx: 0, Data: avcc(mp2tP), Time: 40 * time.Millisecond},
		{Idx: 0, Data: avcc(mp2tP), Time: 80 * time.Millisecond},
	}
	for _, f := range frames {
		if err = m.WritePacket(f); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

// TestMP2T muxes H.264 and AAC into MPEG-TS, sends it as RTP payload 33
// and expects the H.264 access units back.
func TestMP2T(t *testing.T) { testMP2T(t, false) }

func TestTimelineMP2T(t *testing.T) { testMP2T(t, true) }

func testMP2T(t *testing.T, syncAV bool) {
	tsdata := muxMP2T(t)

	c := &Client{setupMap: []int{0}}
	st := &Stream{Sdp: sdp.Media{PayloadType: 33, MP2T: true}, client: c}
	if err := st.makeCodecData(); err != nil {
		t.Fatal(err)
	}
	c.streams = []*Stream{st}
	if syncAV {
		c.SyncAV = true
		c.setupIdx = []int{0}
		c.startTimeline([]TrackSnapshot{{HasRTPTime: true, RTPTime: 90000}})
	}

	// 7 TS packets per RTP packet, as most servers send.
	var blocks [][]byte
	for seq := 0; len(tsdata) > 0; seq++ {
		n := min(7*188, len(tsdata))
		blocks = append(blocks, block(0, 33, false, uint16(seq), uint32(seq), tsdata[:n]))
		tsdata = tsdata[n:]
	}
	out := feed(t, c, blocks...)

	if st.CodecData == nil {
		t.Fatal("no codec data from the in-band SPS and PPS")
	}
	if st.isAudio() {
		t.Fatal("MP2T stream taken for audio")
	}
	// The last frame stays buffered until the next PES packet starts.
	if len(out) != 2 {
		t.Fatalf("got %d packets, want 2", len(out))
	}
	if !out[0].IsKeyFrame || !bytes.Equal(out[0].Data, avcc(mp2tIDR)) {
		t.Fatalf("first packet: key=%v data=%x", out[0].IsKeyFrame, out[0].Data)
	}
	if out[1].IsKeyFrame || !bytes.Equal(out[1].Data, avcc(mp2tP)) {
		t.Fatalf("second packet: key=%v data=%x", out[1].IsKeyFrame, out[1].Data)
	}
	if out[0].Time != 0 || out[1].Time != 40*time.Millisecond {
		t.Fatalf("times %v %v, want 0 40ms", out[0].Time, out[1].Time)
	}
}

func TestMP2TBadPayloadDoesNotPanic(t *testing.T) {
	st := &Stream{Sdp: sdp.Media{PayloadType: 33, MP2T: true}}
	st.makeCodecData()
	for _, p := range [][]byte{nil, {0x47}, bytes.Repeat([]byte{0xff}, 188), append([]byte{0x47, 0x40, 0x00, 0x10}, make([]byte, 184)...)} {
		rtp := append([]byte{0x80, 33, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1}, p...)
		st.handleRtpPacket(rtp)
	}
}
