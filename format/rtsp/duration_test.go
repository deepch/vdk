package rtsp

import (
	"bytes"
	"math"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

func TestAudioDuration(t *testing.T) {
	for _, tt := range []struct {
		typ  av.CodecType
		pt   byte
		rate int
		data []byte
		want time.Duration
	}{
		{av.PCM_ALAW, 8, 8000, make([]byte, 160), 20 * time.Millisecond},
		{av.PCM_MULAW, 0, 0, make([]byte, 80), 10 * time.Millisecond},
		{av.PCM_MULAW, 96, 8000, make([]byte, 80), 0},
		{av.OPUS, 99, 48000, []byte{3, 2, 1, 2}, 20 * time.Millisecond},
		{av.OPUS, 99, 48000, []byte{3, 0}, 0},
	} {
		s := &Stream{Sdp: sdp.Media{Type: tt.typ, PayloadType: int(tt.pt), TimeScale: tt.rate}}
		c := Client{streams: []*Stream{s}, setupMap: []int{0}}
		for i, ts := range []uint32{0xffffff00, 256} {
			rtp := block(0, tt.pt, true, uint16(65535+3*i), ts, tt.data)[4:]
			rtp[0] |= 0x20
			if err := s.handleRtpPacket(append(rtp, 0, 2)); err != nil {
				t.Fatal(err)
			}
			p, ok := c.popPacket(0)
			if !ok || !bytes.Equal(p.Data, tt.data) || p.Duration != tt.want || p.CompositionTime != 0 || p.Time != time.Duration(i)*512*time.Second/time.Duration(s.timeScale()) {
				t.Fatalf("pt %d: %+v", tt.pt, p)
			}
		}
	}
}

func TestAACDuration(t *testing.T) {
	const lc = 1024 * time.Second / 48000
	for _, tt := range []struct {
		config, params string
		want           time.Duration
	}{
		{"1190", "", lc}, {"1194", "", 20 * time.Millisecond}, {"1210", "", 1024 * time.Second / 44100},
		{"1190", ";constantDuration=1024", lc}, {"1190", ";constantDuration=960", 0},
		{"1190", ";constantDuration", 0}, {"1190", ";sizeLength=bad", 0}, {"1190", ";config=1194", 0},
		{"1190", ";indexLength=bad", 0}, {"1190", ";indexDeltaLength=4", 0}, {"1190", ";config=1190", lc},
		{"1190", ";constantDuration=0", 0}, {"1190", ";constantDuration=oops", 0},
		{"1190", ";constantDuration=4294967296", 0}, {"1190", ";constantDuration=1024;constantDuration=960", 0},
		{"1190z", "", 0}, {"1191", "", 0}, {"119000", "", 0}, {"2990", "", 0},
		{"2990", "; ConstantDuration = 2048", 2 * 1024 * time.Second / 48000},
	} {
		_, m, _, ticks := sdp.ParseWithDurations("m=audio 0 RTP/AVP 97 98\na=fmtp:98 constantDuration=99\na=fmtp:97 config=" + tt.config + tt.params + "\na=rtpmap:97 MPEG4-GENERIC/48000/2")
		if got, _ := aacTiming(m[0], ticks[0]); got != tt.want {
			t.Errorf("%+v got %v", tt, got)
		}
	}
	if d, step := aacTiming(sdp.Media{}, 1024); d != 0 || step != 0 {
		t.Fatal("missing clock")
	}
}

func TestAACDurationReconnect(t *testing.T) {
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		tracks := "m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/48000/2\r\na=fmtp:97 config=2990;mode=AAC-hbr"
		if n == 1 {
			tracks += ";constantDuration=2048"
		}
		reconnectMedia(c, tracks+"\r\na=control:a\r\n", block(0, 97, true, 1, 0xfffffe00, []byte{0, 32, 0, 8, 0, 9, 1, 2}))
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond})
	defer r.Close()
	for i := 0; i < 4; i++ {
		p, err := r.ReadPacket()
		want := 2048 * time.Second / 48000
		if i >= 2 {
			want = 0
		}
		if err != nil || p.Duration != want || p.CompositionTime != 0 || len(p.Data) != 1 || p.Data[0] != byte(i%2+1) {
			t.Fatalf("AU %d: %+v %v", i, p, err)
		}
	}
}

func TestDurationWrongPayloadType(t *testing.T) {
	s := &Stream{Sdp: sdp.Media{PayloadType: 8, Type: av.PCM_ALAW}}
	if err := s.handleRtpPacket(block(0, 13, true, 1, 0, []byte{1})[4:]); err != nil {
		t.Fatal(err)
	}
	if len(s.out) != 1 || s.out[0].duration != 0 {
		t.Fatal(s.out)
	}
}

func TestAACAggregateTiming(t *testing.T) {
	for _, tt := range []struct {
		params   string
		step     uint32
		duration time.Duration
	}{
		{"config=1194", 960, 20 * time.Millisecond},
		{"config=1190", 1024, 1024 * time.Second / 48000},
		{"config=2990;constantDuration=960", 960, 20 * time.Millisecond},
		{"config=1190;constantDuration=1024", 1024, 1024 * time.Second / 48000},
		{"config=1194;constantDuration=1024", 1024, 0},
		{"config=1194;sizeLength=bad", 1024, 0},
		{"config=2990", 1024, 0},
	} {
		_, m, _, ticks := sdp.ParseWithDurations("m=audio 0 RTP/AVP 97\na=rtpmap:97 MPEG4-GENERIC/48000/2\na=fmtp:97 " + tt.params)
		s := &Stream{Sdp: m[0]}
		s.aacDuration, s.aacStep = aacTiming(s.Sdp, ticks[0])
		c := Client{streams: []*Stream{s}, setupMap: []int{0}}
		// First index 5 doesn't shift the base. Skip two AUs, then none.
		rtp := block(0, 97, true, 65535, 0xfffffe00, []byte{0, 48, 0, 13, 0, 10, 0, 8, 1, 2, 3})[4:]
		if err := s.handleRtpPacket(rtp); err != nil {
			t.Fatal(err)
		}
		for i, index := range []uint32{0, 3, 4} {
			p, ok := c.popPacket(0)
			want := time.Duration(index*tt.step) * time.Second / 48000
			if !ok || p.Time != want || p.Duration != tt.duration || p.CompositionTime != 0 || len(p.Data) != 1 || p.Data[0] != byte(i+1) {
				t.Fatalf("%s AU %d: %+v want time %v duration %v", tt.params, i, p, want, tt.duration)
			}
		}
	}
}

func TestAACStepBounds(t *testing.T) {
	for _, tt := range []struct {
		ticks uint64
		delta byte
		valid bool
	}{
		{math.MaxUint32, 0, false}, {math.MaxUint32, 2, false},
		{math.MaxInt32, 0, true}, {math.MaxInt32 + 1, 0, false},
		{math.MaxInt32 / 3, 2, true}, {math.MaxInt32/3 + 1, 2, false},
		{math.MaxInt32 / 8, 7, true}, {math.MaxInt32/8 + 1, 7, false},
		{1 << 30, 7, false}, // uint32 multiplication would silently wrap to zero.
	} {
		_, m, _, ticks := sdp.ParseWithDurations("m=audio 0 RTP/AVP 97\na=rtpmap:97 MPEG4-GENERIC/48000/2\na=fmtp:97 config=2990;constantDuration=" + strconv.FormatUint(tt.ticks, 10))
		s := &Stream{Sdp: m[0]}
		s.aacDuration, s.aacStep = aacTiming(s.Sdp, ticks[0])
		c := Client{streams: []*Stream{s}, setupMap: []int{0}}
		if tt.ticks > math.MaxInt32 && (s.aacStep != 0 || s.aacDuration != 0) {
			t.Fatalf("untrusted step %d accepted", tt.ticks)
		}
		// First index 7 is not a delta. A late invalid gap affects the whole packet.
		rtp := block(0, 97, true, 65535, 0xfffffe00, []byte{0, 48, 0, 15, 0, 8, 0, 8 | tt.delta, 1, 2, 3})[4:]
		if err := s.handleRtpPacket(rtp); err != nil {
			t.Fatal(err)
		}
		step, dur := tt.ticks, time.Duration(0)
		if tt.valid {
			dur = time.Duration(step) * time.Second / 48000
		} else {
			step = 1024
		}
		for i, index := range []uint64{0, 1, 2 + uint64(tt.delta)} {
			p, ok := c.popPacket(0)
			want := time.Duration(index*step) * time.Second / 48000
			if !ok || p.Time != want || p.Duration != dur {
				t.Errorf("%+v AU %d got %v/%v want %v/%v", tt, i, p.Time, p.Duration, want, dur)
			}
		}
	}
}
