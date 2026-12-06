package dvrip

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

var (
	testSPS  = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS  = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	testSPS2 = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0c, 0x83, 0xc6, 0x0c, 0xa8}

	h265VPS = mustHex("40010c01ffff01600000030090000003000003005dba0240")
	h265SPS = mustHex("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	h265PPS = mustHex("4401c172b44240")
)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return b
}

func demuxAll(d *demuxer, stream []byte) (pkts []av.Packet) {
	fr := newFrameReader(bytes.NewReader(stream))
	for {
		f, err := fr.next()
		if err != nil {
			return
		}
		if pkt, ok := d.handle(&f); ok {
			pkts = append(pkts, pkt)
		}
	}
}

func TestDemuxH264(t *testing.T) {
	idr := []byte{0x65, 0x88, 1, 2}
	p1 := []byte{0x41, 0x9a, 3}
	var stream []byte
	stream = append(stream, pFrame(annexB(p1))...)                        // before the codec: dropped
	stream = append(stream, audioFrame(mediaG711A, make([]byte, 160))...) // before a key frame: dropped
	stream = append(stream, iFrame(mediaH264, 20, annexB([]byte{0x09, 0xf0}, testSPS, testPPS, []byte{0x06, 5}, idr))...)
	stream = append(stream, pFrame(annexB(p1))...)
	stream = append(stream, audioFrame(mediaG711A, make([]byte, 160))...)

	d := &demuxer{}
	pkts := demuxAll(d, stream)
	if len(pkts) != 3 {
		t.Fatalf("got %d packets, want 3", len(pkts))
	}
	streams := d.streams()
	if len(streams) != 2 || streams[0].Type() != av.H264 || streams[1].Type() != av.PCM_ALAW {
		t.Fatalf("streams = %v", streams)
	}
	if w := streams[0].(h264parser.CodecData).Width(); w != 640 {
		t.Errorf("width = %d", w)
	}

	key := pkts[0]
	if !key.IsKeyFrame || key.Idx != videoIdx || key.Time != 0 || key.Duration != 50*time.Millisecond {
		t.Errorf("key packet = %+v", key)
	}
	// Only the slice; AUD, SEI and parameter sets are dropped.
	if !bytes.Equal(key.Data, avcc(idr)) {
		t.Errorf("key data = %x", key.Data)
	}
	if p := pkts[1]; p.IsKeyFrame || p.Time != 50*time.Millisecond || !bytes.Equal(p.Data, avcc(p1)) {
		t.Errorf("P packet = %+v", p)
	}
	// Audio starts at the video clock; 160 samples at 8 kHz = 20ms.
	if a := pkts[2]; a.Idx != audioIdx || a.Time != 100*time.Millisecond || a.Duration != 20*time.Millisecond || len(a.Data) != 160 {
		t.Errorf("audio packet = %+v", a)
	}
}

func TestDemuxH264MultiSliceFrame(t *testing.T) {
	s1, s2 := []byte{0x65, 1}, []byte{0x65, 2}
	d := &demuxer{}
	pkts := demuxAll(d, iFrame(mediaH264, 25, annexB(testSPS, testPPS, s1, s2)))
	if len(pkts) != 1 || !bytes.Equal(pkts[0].Data, avcc(s1, s2)) {
		t.Fatalf("pkts = %+v", pkts)
	}
}

func TestDemuxCodecChange(t *testing.T) {
	d := &demuxer{}
	demuxAll(d, iFrame(mediaH264, 25, annexB(testSPS, testPPS, []byte{0x65, 1})))
	d.endProbe()
	old := d.video

	demuxAll(d, iFrame(mediaH264, 25, annexB(testSPS, testPPS, []byte{0x65, 1})))
	if d.changed {
		t.Fatal("same parameter sets reported as a change")
	}
	demuxAll(d, iFrame(mediaH264, 25, annexB(testSPS2, testPPS, []byte{0x65, 1})))
	if !d.changed || !bytes.Equal(d.sps, testSPS2) || old.(h264parser.CodecData).Width() == d.video.(h264parser.CodecData).Width() {
		t.Fatal("new SPS not reported as a change")
	}
}

func TestDemuxH265(t *testing.T) {
	idr := []byte{0x26, 0x01, 0xaf, 1, 2} // IDR_W_RADL
	trail := []byte{0x02, 0x01, 0xd0, 3}  // TRAIL_R
	var stream []byte
	stream = append(stream, iFrame(mediaH265, 25, annexB(h265VPS, h265SPS, h265PPS, idr))...)
	stream = append(stream, pFrame(annexB(trail))...)

	d := &demuxer{}
	pkts := demuxAll(d, stream)
	if len(pkts) != 2 {
		t.Fatalf("got %d packets", len(pkts))
	}
	if s := d.streams(); len(s) != 1 || s[0].Type() != av.H265 {
		t.Fatalf("streams = %v", s)
	}
	if _, ok := d.video.(h265parser.CodecData); !ok {
		t.Fatalf("codec data is %T", d.video)
	}
	if !pkts[0].IsKeyFrame || !bytes.Equal(pkts[0].Data, avcc(idr)) {
		t.Errorf("key packet = %+v", pkts[0])
	}
	if pkts[1].IsKeyFrame || !bytes.Equal(pkts[1].Data, avcc(trail)) {
		t.Errorf("P packet = %+v", pkts[1])
	}
}

func TestDemuxSkipsUnsupported(t *testing.T) {
	var stream []byte
	stream = append(stream, iFrame(mediaMPEG4, 25, []byte{0, 0, 1, 0xb6, 1})...)
	stream = append(stream, audioFrame(0x0a, make([]byte, 160))...)
	d := &demuxer{}
	if pkts := demuxAll(d, stream); len(pkts) != 0 || d.streams() != nil || d.audio != nil {
		t.Fatalf("pkts = %v, streams = %v", pkts, d.streams())
	}
}

func TestDemuxDisableAudioAndLateAudio(t *testing.T) {
	key := iFrame(mediaH264, 25, annexB(testSPS, testPPS, []byte{0x65, 1}))
	audio := audioFrame(mediaG711A, make([]byte, 160))

	d := &demuxer{disableAudio: true}
	if pkts := demuxAll(d, append(append([]byte{}, key...), audio...)); len(pkts) != 1 || len(d.streams()) != 1 {
		t.Fatalf("disabled audio: pkts = %v", pkts)
	}

	// Audio that appears after probing is not a stream.
	d = &demuxer{}
	demuxAll(d, key)
	d.endProbe()
	if pkts := demuxAll(d, audio); len(pkts) != 0 || len(d.streams()) != 1 {
		t.Fatalf("late audio: pkts = %v", pkts)
	}
}
