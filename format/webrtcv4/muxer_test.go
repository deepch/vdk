package webrtcv4

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xe8}
	testPPS = []byte{0x68, 0xce, 0x3c, 0x80}
	testIDR = []byte{0x65, 0x88, 0x84, 0x21, 0xa0, 0x33, 0x10}
	testP   = []byte{0x41, 0x9a, 0x02, 0x04, 0x11}
	testAUD = []byte{0x09, 0xf0}
)

func h264Codec() h264parser.CodecData {
	return h264parser.CodecData{RecordInfo: h264parser.AVCDecoderConfRecord{
		SPS: [][]byte{testSPS}, PPS: [][]byte{testPPS},
	}}
}

// avcc builds a length-prefixed access unit, as format/rtsp produces.
func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return b
}

func annexB(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = append(b, startCode...)
		b = append(b, n...)
	}
	return b
}

func TestH264Frame(t *testing.T) {
	tests := []struct {
		name string
		pkt  av.Packet
		want []byte
		key  bool
	}{
		{"idr gets parameter sets", av.Packet{Data: avcc(testIDR)}, annexB(testSPS, testPPS, testIDR), true},
		{"in-band parameter sets kept once", av.Packet{Data: avcc(testSPS, testPPS, testIDR)}, annexB(testSPS, testPPS, testIDR), true},
		{"annex b input", av.Packet{Data: annexB(testIDR)}, annexB(testSPS, testPPS, testIDR), true},
		{"p frame untouched", av.Packet{Data: avcc(testP)}, annexB(testP), false},
		{"aud dropped", av.Packet{Data: avcc(testAUD, testP)}, annexB(testP), false},
		{"multi-slice access unit", av.Packet{Data: avcc(testIDR, testIDR)}, annexB(testSPS, testPPS, testIDR, testIDR), true},
		{"flagged key frame without idr", av.Packet{IsKeyFrame: true, Data: avcc(testP)}, annexB(testSPS, testPPS, testP), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, err := newTrack(h264Codec())
			if err != nil {
				t.Fatal(err)
			}
			got, key := tr.videoFrame(tt.pkt)
			if !bytes.Equal(got, tt.want) || key != tt.key {
				t.Fatalf("got %x key=%v, want %x key=%v", got, key, tt.want, tt.key)
			}
		})
	}
}

func TestH264FrameUsesInBandUpdate(t *testing.T) {
	tr, _ := newTrack(h264Codec())
	newSPS := []byte{0x67, 0x64, 0x00, 0x28}
	buf := avcc(newSPS, testPPS, testIDR)
	tr.videoFrame(av.Packet{Data: buf})
	buf[5] = 0xff // the demuxer may reuse its buffer
	got, _ := tr.videoFrame(av.Packet{Data: avcc(testIDR)})
	if want := annexB(newSPS, testPPS, testIDR); !bytes.Equal(got, want) {
		t.Fatalf("got %x, want %x", got, want)
	}
}

func TestUpdateCodec(t *testing.T) {
	m := NewMuxer(Options{})
	tr, _ := newTrack(h264Codec())
	m.tracks[0] = tr
	newSPS := []byte{0x67, 0x64, 0x00, 0x28}
	c := h264parser.CodecData{RecordInfo: h264parser.AVCDecoderConfRecord{SPS: [][]byte{newSPS}, PPS: [][]byte{testPPS}}}
	if err := m.UpdateCodec(0, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := tr.videoFrame(av.Packet{Data: avcc(testIDR)}); !bytes.HasPrefix(got, annexB(newSPS)) {
		t.Fatalf("old SPS still used: %x", got)
	}
	if err := m.UpdateCodec(0, codec.NewPCMAlawCodecData()); !errors.Is(err, ErrCodecChanged) {
		t.Fatalf("type change: %v", err)
	}
}

func TestTimestamp(t *testing.T) {
	ms := time.Millisecond
	video, _ := newTrack(h264Codec())
	base := video.timestamp(10 * time.Second)
	steps := []struct {
		pts  time.Duration
		want uint32 // ticks after base
	}{
		{10*time.Second + 40*ms, 3600},
		{10*time.Second + 40*ms, 3600}, // same picture
		{10*time.Second + 80*ms, 7200},
		{10*time.Second + 60*ms, 5400},   // B-frame
		{10*time.Second + 120*ms, 10800}, // step 60ms
		{time.Hour, 10800 + 5400},        // discontinuity: one step later
		{time.Hour + 40*ms, 10800 + 5400 + 3600},
	}
	for i, s := range steps {
		if got := video.timestamp(s.pts) - base; got != s.want {
			t.Fatalf("step %d: %d ticks, want %d", i, got, s.want)
		}
	}

	// No int64 overflow on long-running streams.
	long, _ := newTrack(h264Codec())
	b := long.timestamp(0)
	for pts := 4 * time.Second; pts < 40*time.Hour; pts += 4 * time.Second {
		long.timestamp(pts)
	}
	want := uint32(uint64(40*3600*90000) % (1 << 32))
	if got := long.timestamp(40*time.Hour) - b; got != want {
		t.Fatalf("after 40h: %d ticks, want %d", got, want)
	}

	pcma, _ := newTrack(codec.NewPCMAlawCodecData())
	base = pcma.timestamp(0)
	pcma.timestamp(20 * ms)
	if got := pcma.timestamp(20*ms) - base; got != 320 {
		t.Fatalf("audio with repeated time: %d, want 320", got)
	}
}

func TestSupported(t *testing.T) {
	if !Supported(h264Codec()) || !Supported(codec.NewPCMAlawCodecData()) || !Supported(codec.NewOpusCodecData(48000, av.CH_STEREO)) {
		t.Fatal("common codecs not supported")
	}
	if Supported(nil) || Supported(g711x16k{}) {
		t.Fatal("16 kHz G.711 cannot be signalled")
	}
}

func TestAnswerErrors(t *testing.T) {
	_, offer := newViewer(t, webrtc.RTPCodecTypeVideo)
	m := NewMuxer(Options{Configure: loopback})
	if _, err := m.Answer(context.Background(), []av.CodecData{nil, g711x16k{}}, offer); !errors.Is(err, ErrNoTracks) {
		t.Fatalf("want ErrNoTracks, got %v", err)
	}
	select {
	case <-m.Done():
	default:
		t.Fatal("muxer not closed after failed Answer")
	}
	if _, err := m.Answer(context.Background(), []av.CodecData{h264Codec()}, offer); !errors.Is(err, ErrHeaderWritten) {
		t.Fatalf("second Answer: %v", err)
	}
	if _, err := NewMuxer(Options{}).WriteHeader([]av.CodecData{h264Codec()}, "%%%"); err == nil {
		t.Fatal("bad base64 accepted")
	}
	if _, err := NewMuxer(Options{}).Answer(context.Background(), []av.CodecData{h264Codec()}, "v=0"); err == nil {
		t.Fatal("bad SDP accepted")
	}
}

func TestCloseIdempotent(t *testing.T) {
	m := NewMuxer(Options{})
	m.Close()
	m.Close()
	<-m.Done()
	if err := m.WritePacket(av.Packet{Data: []byte{1}}); !errors.Is(err, ErrClosed) {
		t.Fatalf("WritePacket after Close: %v", err)
	}
}

func loopback(se *webrtc.SettingEngine) {
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(0) // disabled
}

// viewer is a pion peer that plays the browser.
type viewer struct {
	pc    *webrtc.PeerConnection
	video chan *rtp.Packet
	audio chan *rtp.Packet
}

func newViewer(t *testing.T, kinds ...webrtc.RTPCodecType) (*viewer, string) {
	t.Helper()
	se := webrtc.SettingEngine{}
	loopback(&se)
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if len(kinds) == 0 {
		kinds = []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio}
	}
	for _, k := range kinds {
		if _, err := pc.AddTransceiverFromKind(k, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	v := &viewer{pc: pc, video: make(chan *rtp.Packet, 1000), audio: make(chan *rtp.Packet, 1000)}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		ch := v.audio
		if tr.Kind() == webrtc.RTPCodecTypeVideo {
			ch = v.video
		}
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			ch <- p
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return v, pc.LocalDescription().SDP
}

// connect negotiates a muxer with the viewer and waits for both sides.
func connect(t *testing.T, v *viewer, offer string, m *Muxer, codecs []av.CodecData) {
	t.Helper()
	answer, err := m.Answer(context.Background(), codecs, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.Connected():
	case <-time.After(10 * time.Second):
		t.Fatal("not connected")
	}
}

func TestEndToEndTiming(t *testing.T) {
	v, offer := newViewer(t)
	m := NewMuxer(Options{Configure: loopback})
	defer m.Close()

	// Before the connection everything is dropped quietly.
	if err := m.WritePacket(av.Packet{Idx: 0, IsKeyFrame: true, Data: avcc(testIDR)}); err != nil {
		t.Fatal(err)
	}
	connect(t, v, offer, m, []av.CodecData{h264Codec(), codec.NewPCMAlawCodecData()})

	// Audio and P frames before the first key frame never reach the
	// viewer; then a two-slice IDR, a big P frame and a small one.
	big := append([]byte{0x41}, bytes.Repeat([]byte{0x55}, 3000)...)
	ms := time.Millisecond
	pkts := []av.Packet{
		{Idx: 1, Time: 0, Data: make([]byte, 160)},
		{Idx: 0, Time: 0, Data: avcc(testP)},
		{Idx: 0, Time: 40 * ms, IsKeyFrame: true, Data: avcc(testIDR, testIDR)},
		{Idx: 1, Time: 40 * ms, Data: make([]byte, 160)},
		{Idx: 0, Time: 80 * ms, Data: avcc(big)},
		{Idx: 0, Time: 120 * ms, Data: avcc(testP)},
		{Idx: 7, Data: []byte{1}}, // unknown index is ignored
	}
	for _, p := range pkts {
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}

	type frame struct {
		ts      uint32
		packets int
	}
	var frames []frame
	deadline := time.After(10 * time.Second)
	for len(frames) < 3 {
		select {
		case p := <-v.video:
			if len(frames) == 0 || frames[len(frames)-1].packets < 0 {
				frames = append(frames, frame{ts: p.Timestamp})
			}
			f := &frames[len(frames)-1]
			if p.Timestamp != f.ts {
				t.Fatalf("timestamp changed inside a frame: %d -> %d", f.ts, p.Timestamp)
			}
			f.packets++
			if p.Marker {
				f.packets = -f.packets // closed
			}
		case <-deadline:
			t.Fatalf("got %d frames", len(frames))
		}
	}
	if d := frames[1].ts - frames[0].ts; d != 3600 {
		t.Fatalf("IDR -> P: %d ticks, want 3600", d)
	}
	if d := frames[2].ts - frames[1].ts; d != 3600 {
		t.Fatalf("P -> P: %d ticks, want 3600", d)
	}
	if frames[1].packets > -3 {
		t.Fatalf("3000 byte frame sent as %d packets", -frames[1].packets)
	}
	select {
	case p := <-v.audio:
		_ = p // only audio after the key frame was sent
	case <-time.After(5 * time.Second):
		t.Fatal("no audio")
	}
	select {
	case p := <-v.audio:
		t.Fatalf("audio before the first key frame leaked: ts %d", p.Timestamp)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestUnnegotiatedTrackIsSkipped(t *testing.T) {
	// The viewer only wants video, so audio must not hold video back or
	// fail the answer.
	v, offer := newViewer(t, webrtc.RTPCodecTypeVideo)
	m := NewMuxer(Options{Configure: loopback})
	defer m.Close()
	connect(t, v, offer, m, []av.CodecData{codec.NewPCMAlawCodecData(), h264Codec()})
	if len(m.tracks) != 1 || m.tracks[1] == nil {
		t.Fatalf("tracks: %v", m.tracks)
	}
	answer := v.pc.RemoteDescription().SDP
	if strings.Contains(answer, "PCMA") {
		t.Fatal("answer offers audio the viewer did not ask for")
	}
}

func TestAnswerDoesNotWaitForDeadSTUN(t *testing.T) {
	_, offer := newViewer(t)
	m := NewMuxer(Options{
		ICEServers:    []string{"stun:192.0.2.1:3478"}, // TEST-NET, never answers
		GatherTimeout: 300 * time.Millisecond,
		Configure:     loopback,
	})
	defer m.Close()
	start := time.Now()
	answer, err := m.Answer(context.Background(), []av.CodecData{h264Codec()}, offer)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Answer took %v", d)
	}
	if !strings.Contains(answer, "a=candidate") {
		t.Fatal("answer has no candidates")
	}
}

func TestPeerCloseEndsMuxer(t *testing.T) {
	v, offer := newViewer(t)
	m := NewMuxer(Options{Configure: loopback})
	connect(t, v, offer, m, []av.CodecData{h264Codec()})
	v.pc.Close()
	select {
	case <-m.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("muxer did not notice the peer leaving")
	}
	if m.WritePacket(av.Packet{Data: avcc(testIDR)}) == nil {
		t.Fatal("WritePacket after peer left returned nil")
	}
}

func TestConnectTimeout(t *testing.T) {
	_, offer := newViewer(t) // never gets the answer
	m := NewMuxer(Options{Configure: loopback, ConnectTimeout: 200 * time.Millisecond})
	if _, err := m.Answer(context.Background(), []av.CodecData{h264Codec()}, offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not closed")
	}
	if !errors.Is(m.Err(), ErrConnectTimeout) {
		t.Fatalf("Err = %v", m.Err())
	}
}

// g711x16k is wideband PCMA, which WebRTC cannot signal.
type g711x16k struct{}

func (g711x16k) Type() av.CodecType                           { return av.PCM_ALAW }
func (g711x16k) SampleRate() int                              { return 16000 }
func (g711x16k) ChannelLayout() av.ChannelLayout              { return av.CH_MONO }
func (g711x16k) SampleFormat() av.SampleFormat                { return av.S16 }
func (g711x16k) PacketDuration([]byte) (time.Duration, error) { return 0, nil }
