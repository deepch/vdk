package whip

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xce, 0x3c, 0x80}
	testIDR = []byte{0x65, 0x88, 0x84, 0x21, 0xa0, 0x33, 0x10}
	testP   = []byte{0x41, 0x9a, 0x02, 0x04}
	testAUD = []byte{0x09, 0xf0}
)

func annexB(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = append(b, 0, 0, 0, 1)
		b = append(b, n...)
	}
	return b
}

func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = append(b, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
		b = append(b, n...)
	}
	return b
}

func loopback(se *webrtc.SettingEngine) {
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(0)
}

// publisher is a pion peer that plays OBS.
type publisher struct {
	pc           *webrtc.PeerConnection
	video, audio *webrtc.TrackLocalStaticSample
}

func newPublisher(t *testing.T, audioMime string) *publisher {
	t.Helper()
	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	loopback(&se)
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	p := &publisher{pc: pc}
	p.video, _ = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "video", "obs")
	clock := uint32(48000)
	if audioMime != webrtc.MimeTypeOpus {
		clock = 8000
	}
	p.audio, _ = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: audioMime, ClockRate: clock}, "audio", "obs")
	for _, tr := range []webrtc.TrackLocal{p.video, p.audio} {
		if _, err := pc.AddTransceiverFromTrack(tr, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *publisher) publish(t *testing.T, url, token string) *http.Response {
	t.Helper()
	if ld := p.pc.LocalDescription(); ld != nil {
		return post(t, url, token, ld.SDP)
	}
	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return post(t, url, token, p.pc.LocalDescription().SDP)
}

func post(t *testing.T, url, token, offer string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(offer))
	req.Header.Set("Content-Type", "application/sdp")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPublishH264Opus(t *testing.T) { testPublish(t, webrtc.MimeTypeOpus, av.OPUS) }
func TestPublishH264PCMA(t *testing.T) { testPublish(t, webrtc.MimeTypePCMA, av.PCM_ALAW) }
func TestPublishH264PCMU(t *testing.T) { testPublish(t, webrtc.MimeTypePCMU, av.PCM_MULAW) }

func testPublish(t *testing.T, audioMime string, audioType av.CodecType) {
	sessions := make(chan *Session, 1)
	srv := NewServer(Options{
		Token:         "secret",
		NoDefaultSTUN: true,
		Configure:     loopback,
		OnPublish:     func(s *Session) { sessions <- s },
	})
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()

	p := newPublisher(t, audioMime)
	if resp := p.publish(t, hs.URL+"/whip/live", "wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token: %v", resp.Status)
	}
	resp := p.publish(t, hs.URL+"/whip/live", "secret")
	answer, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || resp.Header.Get("Content-Type") != "application/sdp" {
		t.Fatalf("POST: %v %q", resp.Status, answer)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/whip/live/") {
		t.Fatalf("Location %q", loc)
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}

	sess := <-sessions
	if sess.Path() != "/whip/live" || !strings.HasSuffix(loc, sess.ID()) {
		t.Fatalf("path %q id %q", sess.Path(), sess.ID())
	}

	// Send frames until the session has read some: the first ones may be
	// lost while ICE and DTLS come up.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		audio := make([]byte, 160)
		if audioMime == webrtc.MimeTypeOpus {
			audio = []byte{0xf8, 0xff, 0xfe} // 20 ms CELT frame
		}
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			p.audio.WriteSample(media.Sample{Data: audio, Duration: 20 * time.Millisecond})
			if i%2 == 0 {
				data := annexB(testAUD, testP)
				if i%20 == 0 {
					data = annexB(testAUD, testSPS, testPPS, testIDR)
				}
				p.video.WriteSample(media.Sample{Data: data, Duration: 40 * time.Millisecond})
			}
		}
	}()

	codecs, err := sess.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != audioType {
		t.Fatalf("streams %v", codecs)
	}
	var key, inter, audio int
	var lastAudio time.Duration = -1
	for key < 2 || inter < 2 || audio < 10 {
		pkt, err := sess.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case pkt.Idx == 0 && pkt.IsKeyFrame:
			if !bytes.Equal(pkt.Data, avcc(testIDR)) {
				t.Fatalf("key frame %x", pkt.Data)
			}
			key++
		case pkt.Idx == 0:
			if key == 0 {
				t.Fatal("inter frame before the first key frame")
			}
			if !bytes.Equal(pkt.Data, avcc(testP)) {
				t.Fatalf("inter frame %x", pkt.Data)
			}
			inter++
		case pkt.Idx == 1:
			if pkt.Time <= lastAudio {
				t.Fatalf("audio time %v after %v", pkt.Time, lastAudio)
			}
			lastAudio = pkt.Time
			audio++
		}
	}

	// DELETE ends the session.
	req, _ := http.NewRequest(http.MethodDelete, hs.URL+loc, nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE: %v %v", resp.Status, err)
	}
	for {
		if _, err := sess.ReadPacket(); err != nil {
			if err != io.EOF {
				t.Fatalf("after DELETE: %v", err)
			}
			break
		}
	}
	if n := len(srv.Sessions()); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}

func TestBadRequests(t *testing.T) {
	srv := NewServer(Options{NoDefaultSTUN: true, Configure: loopback})
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()
	for _, tt := range []struct {
		method, ctype, body string
		want                int
	}{
		{http.MethodPost, "text/plain", "v=0", http.StatusUnsupportedMediaType},
		{http.MethodPost, "application/sdp", "garbage", http.StatusBadRequest},
		{http.MethodPatch, "application/trickle-ice-sdpfrag", "", http.StatusMethodNotAllowed},
		{http.MethodDelete, "", "", http.StatusNotFound},
		{http.MethodOptions, "", "", http.StatusNoContent},
	} {
		req, _ := http.NewRequest(tt.method, hs.URL+"/whip/x", strings.NewReader(tt.body))
		if tt.ctype != "" {
			req.Header.Set("Content-Type", tt.ctype)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%s %s: %v, want %d", tt.method, tt.ctype, resp.Status, tt.want)
		}
	}
}

func TestVP8OnlyIsRejected(t *testing.T) {
	srv := NewServer(Options{NoDefaultSTUN: true, Configure: loopback})
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()

	me := &webrtc.MediaEngine{}
	me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, PayloadType: 96}, webrtc.RTPCodecTypeVideo)
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	tr, _ := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "v", "s")
	pc.AddTransceiverFromTrack(tr, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	offer, _ := pc.CreateOffer(nil)
	resp, err := http.Post(hs.URL+"/whip/x", "application/sdp", strings.NewReader(offer.SDP))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("VP8 only: %v", resp.Status)
	}
	if n := len(srv.Sessions()); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}

func TestSprop(t *testing.T) {
	fmtp := "packetization-mode=1;sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(testSPS) + "," + base64.StdEncoding.EncodeToString(testPPS) + ";profile-level-id=42c01e"
	sps, pps := spropParameterSets(fmtp)
	if !bytes.Equal(sps, testSPS) || !bytes.Equal(pps, testPPS) {
		t.Fatalf("%x %x", sps, pps)
	}
}

// A browser raises the resolution with new SPS/PPS and sends key frames
// only when asked.
func TestCodecChangeAndKeyFrameRequests(t *testing.T) {
	sps2 := []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0c, 0x83, 0xc6, 0x0c, 0xa8}
	sessions := make(chan *Session, 1)
	srv := NewServer(Options{NoDefaultSTUN: true, Configure: loopback, KeyFrameInterval: 300 * time.Millisecond, OnPublish: func(s *Session) { sessions <- s }})
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()

	p := newPublisher(t, webrtc.MimeTypeOpus)
	plis := make(chan struct{}, 100)
	for _, s := range p.pc.GetSenders() {
		if s.Track() != nil && s.Track().Kind() == webrtc.RTPCodecTypeVideo {
			go func() {
				for {
					pkts, _, err := s.ReadRTCP()
					if err != nil {
						return
					}
					for _, pk := range pkts {
						if _, ok := pk.(*rtcp.PictureLossIndication); ok {
							select {
							case plis <- struct{}{}:
							default:
							}
						}
					}
				}
			}()
		}
	}
	resp := p.publish(t, hs.URL+"/whip/cam", "")
	answer, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}
	sess := <-sessions

	send := make(chan []byte, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tick := time.NewTicker(40 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			var data []byte
			select {
			case <-stop:
				return
			case data = <-send:
			case <-tick.C:
				data = annexB(testP)
				if i < 25 && i%5 == 0 { // key frames until the session is up
					data = annexB(testSPS, testPPS, testIDR)
				}
			}
			p.video.WriteSample(media.Sample{Data: data, Duration: 40 * time.Millisecond})
			p.audio.WriteSample(media.Sample{Data: []byte{0xf8, 0xff, 0xfe}, Duration: 20 * time.Millisecond})
		}
	}()

	codecs, err := sess.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(codecs[0].(h264parser.CodecData).SPS(), testSPS) {
		t.Fatal("first SPS not in Streams")
	}

	// With key frames only at the start, the session asks for more.
	n := 0
	deadline := time.After(5 * time.Second)
	for n < 3 {
		select {
		case <-plis:
			n++
		case <-deadline:
			t.Fatalf("%d PLIs in 5s with KeyFrameInterval 300ms", n)
		}
	}

	send <- annexB(sps2, testPPS, testIDR)
	for {
		pkt, err := sess.ReadPacket()
		if err == ErrCodecChanged {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = pkt
	}
	codecs, err = sess.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(codecs[0].(h264parser.CodecData).SPS(), sps2) {
		t.Fatal("Streams after ErrCodecChanged has the old SPS")
	}
	pkt, err := sess.ReadPacket()
	if err != nil || pkt.Idx != 0 || !pkt.IsKeyFrame || !bytes.Equal(pkt.Data, avcc(testIDR)) {
		t.Fatalf("after ErrCodecChanged: %v key=%v idx=%d %x", err, pkt.IsKeyFrame, pkt.Idx, pkt.Data)
	}
	if err := sess.RequestKeyFrame(); err != nil {
		t.Fatal(err)
	}
}
