package webrtcv4

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// Parameter sets of a 1280x720 libx265 clip.
var (
	testVPS, _    = hex.DecodeString("40010c01ffff01600000030090000003000003005dba0240")
	test265SPS, _ = hex.DecodeString("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	test265PPS, _ = hex.DecodeString("4401c172b44240")
	testIDRW      = []byte{0x26, 0x01, 0xaf, 0x11, 0x22} // IDR_W_RADL (19)
	testCRA       = []byte{0x2a, 0x01, 0xaf, 0x33}       // CRA_NUT (21)
	testTrail     = []byte{0x02, 0x01, 0xd0, 0x44}       // TRAIL_R (1)
	test265AUD    = []byte{0x46, 0x01, 0x50}             // AUD_NUT (35)
)

func h265Codec(t *testing.T) h265parser.CodecData {
	t.Helper()
	c, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(testVPS, test265SPS, test265PPS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestH265Frame(t *testing.T) {
	params := annexB(testVPS, test265SPS, test265PPS)
	for _, tt := range []struct {
		name string
		pkt  av.Packet
		want []byte
		key  bool
	}{
		{"IDR gets VPS SPS PPS", av.Packet{Data: avcc(testIDRW)}, append(bytes.Clone(params), annexB(testIDRW)...), true},
		{"CRA is a key frame", av.Packet{Data: avcc(test265AUD, testCRA, testCRA)}, append(bytes.Clone(params), annexB(testCRA, testCRA)...), true},
		{"in-band sets are kept once", av.Packet{Data: annexB(test265AUD, testVPS, test265SPS, test265PPS, testIDRW)}, append(bytes.Clone(params), annexB(testIDRW)...), true},
		{"trail frame is untouched", av.Packet{Data: avcc(test265AUD, testTrail)}, annexB(testTrail), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr, err := newTrack(h265Codec(t))
			if err != nil {
				t.Fatal(err)
			}
			got, key := tr.videoFrame(tt.pkt)
			if key != tt.key || !bytes.Equal(got, tt.want) {
				t.Fatalf("got %x key=%v\nwant %x key=%v", got, key, tt.want, tt.key)
			}
		})
	}
}

func TestH265SupportedAndOffered(t *testing.T) {
	if !Supported(h265Codec(t)) {
		t.Fatal("H265 not supported")
	}
	if !offers("v=0\r\na=rtpmap:116 H265/90000\r\n", "h265") {
		t.Fatal("H265 rtpmap not found")
	}
	if offers("v=0\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 x=H265/90000\r\n", "H265") {
		t.Fatal("H265 found in an offer without it")
	}
}

// viewerWithout builds an offer from a browser that lacks H265 (Firefox).
func viewerWithout(t *testing.T) (*viewer, string) {
	t.Helper()
	me := &webrtc.MediaEngine{}
	for _, c := range []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"}, PayloadType: 102},
	} {
		if err := me.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	loopback(&se)
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	for _, k := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := pc.AddTransceiverFromKind(k, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	v := &viewer{pc: pc, video: make(chan *rtp.Packet, 1000), audio: make(chan *rtp.Packet, 1000)}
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

func TestH265NotOfferedIsSkipped(t *testing.T) {
	_, offer := viewerWithout(t)
	m := NewMuxer(Options{Configure: loopback})
	defer m.Close()
	if _, err := m.Answer(t.Context(), []av.CodecData{h265Codec(t)}, offer); !errors.Is(err, ErrNoTracks) {
		t.Fatalf("H265 only to a browser without H265: %v, want ErrNoTracks", err)
	}

	// With audio the stream still plays, without the video.
	v, offer := viewerWithout(t)
	m2 := NewMuxer(Options{Configure: loopback})
	defer m2.Close()
	connect(t, v, offer, m2, []av.CodecData{h265Codec(t), codec.NewPCMAlawCodecData()})
	if len(m2.tracks) != 1 || m2.tracks[1] == nil {
		t.Fatalf("tracks: %v, want only audio at index 1", m2.tracks)
	}
}

func TestH265EndToEnd(t *testing.T) {
	v, offer := newViewer(t, webrtc.RTPCodecTypeVideo)
	m := NewMuxer(Options{Configure: loopback})
	defer m.Close()
	connect(t, v, offer, m, []av.CodecData{h265Codec(t)})

	big := append([]byte{0x02, 0x01}, bytes.Repeat([]byte{0x55}, 3000)...)
	ms := time.Millisecond
	for _, p := range []av.Packet{
		{Time: 0, Data: avcc(testTrail)}, // before a key frame: dropped
		{Time: 40 * ms, IsKeyFrame: true, Data: avcc(test265AUD, testIDRW)},
		{Time: 80 * ms, Data: avcc(big)},
	} {
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}

	var first, last *rtp.Packet
	var nalTypes []byte
	frames := 0
	deadline := time.After(10 * time.Second)
	for frames < 2 {
		select {
		case p := <-v.video:
			if first == nil {
				first = p
			}
			if len(p.Payload) >= 2 {
				nalTypes = append(nalTypes, p.Payload[0]>>1&0x3f)
			}
			if p.Marker {
				frames++
				last = p
			}
		case <-deadline:
			t.Fatalf("got %d frames", frames)
		}
	}
	if d := last.Timestamp - first.Timestamp; d != 3600 {
		t.Fatalf("IDR -> TRAIL: %d ticks, want 3600", d)
	}
	// The key frame goes out with its parameter sets, aggregated (48) or
	// as single NAL units; the big frame is fragmented (49).
	if nalTypes[0] != 48 && nalTypes[0] != 32 {
		t.Fatalf("first RTP NAL type %d, want VPS or an aggregation packet", nalTypes[0])
	}
	fu := false
	for _, n := range nalTypes {
		fu = fu || n == 49
	}
	if !fu {
		t.Fatalf("NAL types %v: big frame was not fragmented", nalTypes)
	}
}
