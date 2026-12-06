package rtspv2

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/deepch/vdk/av"
)

func newTestClient(codec av.CodecType) *RTSPClient {
	return &RTSPClient{
		BufferRtpPacket: bytes.NewBuffer(nil),
		videoID:         0,
		audioID:         2,
		videoIDX:        0,
		videoCodec:      codec,
	}
}

// rtpTCP builds an interleaved RTP packet as RTPDemuxer receives it.
func rtpTCP(seq uint16, ts uint32, payload []byte) *[]byte {
	b := make([]byte, 4+12+len(payload))
	b[0], b[1] = '$', 0
	binary.BigEndian.PutUint16(b[2:], uint16(12+len(payload)))
	b[4], b[5] = 0x80, 96
	binary.BigEndian.PutUint16(b[6:], seq)
	binary.BigEndian.PutUint32(b[8:], ts)
	copy(b[16:], payload)
	return &b
}

func demux(c *RTSPClient, payloads ...[]byte) (out []*av.Packet) {
	for i, p := range payloads {
		pkts, _ := c.RTPDemuxer(rtpTCP(uint16(i+1), 9000, p))
		out = append(out, pkts...)
	}
	return
}

// An IDR whose payload happens to contain 00 00 01 must stay one key frame
// (#116): RTP payloads are not Annex B.
func TestH264PayloadIsNotSplit(t *testing.T) {
	idr := []byte{0x65, 0x88, 0x00, 0x00, 0x01, 0x41, 0x9a}
	pkts := demux(newTestClient(av.H264), idr)
	if len(pkts) != 1 || !pkts[0].IsKeyFrame || !bytes.Equal(pkts[0].Data[4:], idr) {
		t.Fatalf("got %d packets, first %+v", len(pkts), pkts)
	}
}

func TestMalformedPayloadsDoNotPanic(t *testing.T) {
	for _, codec := range []av.CodecType{av.H264, av.H265} {
		c := newTestClient(codec)
		demux(c,
			[]byte{},
			[]byte{0x18, 0x00, 0x00},             // STAP-A with a zero size (#114)
			[]byte{0x18, 0x00},                   // STAP-A cut short
			[]byte{0x18, 0xff, 0xff, 0x65},       // STAP-A size past the end
			[]byte{0x1c},                         // FU-A without a header
			[]byte{0x60, 0x01, 0x00},             // H265 AP cut short
			[]byte{0x60, 0x01, 0x00, 0x01, 0x26}, // H265 AP with a 1 byte unit
			[]byte{0x62, 0x01},                   // H265 FU without a header
			[]byte{0x62, 0x01, 0x53, 0xaa},       // H265 FU end without a start
		)
		c.RTPDemuxer(&[]byte{'$', 0, 0, 4, 0x80})                                    // shorter than an RTP header
		c.RTPDemuxer(&[]byte{'$', 0, 0, 12, 0x80, 96, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1}) // no payload
	}
}

func TestH265KeyFramesAndAggregation(t *testing.T) {
	cra := []byte{0x2a, 0x01, 0xaf, 0x33}  // CRA_NUT (21)
	idr := []byte{0x28, 0x01, 0xaf, 0x11}  // IDR_N_LP (20)
	tail := []byte{0x00, 0x01, 0xd0, 0x44} // TRAIL_N (0)
	ap := []byte{0x60, 0x01}               // AP (48) with CRA and TRAIL_N
	for _, u := range [][]byte{cra, tail} {
		ap = append(ap, byte(len(u)>>8), byte(len(u)))
		ap = append(ap, u...)
	}
	// IDR_N_LP split in two fragments.
	fuStart := []byte{0x62, 0x01, 0x80 | 20, 0xaf}
	fuEnd := []byte{0x62, 0x01, 0x40 | 20, 0x11}

	pkts := demux(newTestClient(av.H265), cra, tail, ap, fuStart, fuEnd)
	want := []struct {
		data []byte
		key  bool
	}{{cra, true}, {tail, false}, {cra, true}, {tail, false}, {idr, true}}
	if len(pkts) != len(want) {
		t.Fatalf("got %d packets, want %d", len(pkts), len(want))
	}
	for i, w := range want {
		if !bytes.Equal(pkts[i].Data[4:], w.data) || pkts[i].IsKeyFrame != w.key {
			t.Errorf("packet %d: %x key=%v, want %x key=%v", i, pkts[i].Data[4:], pkts[i].IsKeyFrame, w.data, w.key)
		}
	}
}
