package whep

import (
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/webrtc/v4"
)

var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xe8}
	testPPS = []byte{0x68, 0xce, 0x3c, 0x80}
	testIDR = []byte{0x65, 0x88, 0x84, 0x21, 0xa0, 0x33, 0x10}
	testP   = []byte{0x41, 0x9a, 0x02, 0x04, 0x11}
)

func h264Codec() h264parser.CodecData {
	return h264parser.CodecData{RecordInfo: h264parser.AVCDecoderConfRecord{
		SPS: [][]byte{testSPS}, PPS: [][]byte{testPPS},
	}}
}

func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return b
}

var lanOptions = Options{NoDefaultSTUN: true, GatherTimeout: time.Second}

func TestSupported(t *testing.T) {
	aac, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 4, ChannelConfig: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		c    av.CodecData
		want bool
	}{
		{h264Codec(), true},
		{codec.NewPCMAlawCodecData(), true},
		{codec.NewPCMMulawCodecData(), true},
		{codec.NewOpusCodecData(48000, av.CH_STEREO), true},
		{aac, false},
		{nil, false},
	} {
		if got := Supported(tt.c); got != tt.want {
			t.Errorf("Supported(%v) = %v", tt.c, got)
		}
	}
}

func TestICEServers(t *testing.T) {
	got := Options{ICEServers: []string{"turn:t.example:3478", DefaultSTUN}}.iceServers()
	if len(got) != 2 || got[0] != DefaultSTUN || got[1] != "turn:t.example:3478" {
		t.Fatalf("got %v", got)
	}
	if got := (Options{NoDefaultSTUN: true}).iceServers(); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

// viewer is a WHEP client: recvonly video and audio, non-trickle offer.
type viewer struct {
	pc     *webrtc.PeerConnection
	tracks chan *webrtc.TrackRemote
}

func newViewer(t *testing.T) (*viewer, string) {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	v := &viewer{pc: pc, tracks: make(chan *webrtc.TrackRemote, 4)}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { v.tracks <- tr })
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-done
	return v, pc.LocalDescription().SDP
}

func post(t *testing.T, url, token, sdp string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(sdp))
	req.Header.Set("Content-Type", "application/sdp")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func del(t *testing.T, url, token string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// source writes H264 and PCMA (and AAC, which must be skipped) into a
// queue until stop is closed.
func source(t *testing.T) (*pubsub.Queue, func()) {
	aac, _ := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 4, ChannelConfig: 2,
	})
	q := pubsub.NewQueue()
	q.SetMaxGopCount(1)
	q.WriteHeader([]av.CodecData{h264Codec(), aac, codec.NewPCMAlawCodecData()})
	stop := make(chan struct{})
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			ts := time.Duration(i) * 20 * time.Millisecond
			if i%2 == 0 {
				data, key := avcc(testP), i%50 == 0
				if key {
					data = avcc(testIDR)
				}
				q.WritePacket(av.Packet{Idx: 0, IsKeyFrame: key, Time: ts, Data: data})
			}
			q.WritePacket(av.Packet{Idx: 1, Time: ts, Data: make([]byte, 64)})
			q.WritePacket(av.Packet{Idx: 2, Time: ts, Data: make([]byte, 160)})
		}
	}()
	return q, func() { close(stop); q.Close() }
}

func TestSession(t *testing.T) {
	q, stop := source(t)
	defer stop()
	srv := &Server{
		Options: lanOptions,
		Token:   "secret",
		Open: func(name string) (av.DemuxCloser, error) {
			if name != "cam1" {
				return nil, ErrNotFound
			}
			return q.DelayedGopCount(1), nil
		},
	}
	defer srv.Close()
	mux := http.NewServeMux()
	mux.Handle("/whep/", http.StripPrefix("/whep/", srv))
	ts := httptest.NewServer(mux)
	defer ts.Close()

	v, offer := newViewer(t)

	if res := post(t, ts.URL+"/whep/cam1", "", offer); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	if res := post(t, ts.URL+"/whep/nope", "secret", offer); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown stream: %d", res.StatusCode)
	}

	res := post(t, ts.URL+"/whep/cam1", "secret", offer)
	answer, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status %d: %s", res.StatusCode, answer)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/sdp" {
		t.Fatalf("Content-Type %q", ct)
	}
	loc := res.Header.Get("Location")
	if !strings.HasPrefix(loc, "/whep/cam1/") {
		t.Fatalf("Location %q", loc)
	}
	if strings.Contains(string(answer), "mpeg4-generic") || strings.Contains(string(answer), "webrtc-datachannel") {
		t.Fatalf("unexpected media in answer:\n%s", answer)
	}
	if err := v.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	deadline := time.After(10 * time.Second)
	for len(got) < 2 {
		select {
		case tr := <-v.tracks:
			if _, _, err := tr.ReadRTP(); err != nil {
				t.Fatal(err)
			}
			got[tr.Codec().MimeType] = true
		case <-deadline:
			t.Fatalf("tracks received: %v", got)
		}
	}
	if !got[webrtc.MimeTypeH264] || !got[webrtc.MimeTypePCMA] {
		t.Fatalf("tracks: %v", got)
	}
	if n := srv.Sessions(); n != 1 {
		t.Fatalf("sessions %d", n)
	}

	if code := del(t, ts.URL+"/whep/cam2/"+loc[len("/whep/cam1/"):], "secret"); code != http.StatusNotFound {
		t.Fatalf("DELETE on another stream: %d", code)
	}
	if code := del(t, ts.URL+loc, "secret"); code != http.StatusOK {
		t.Fatalf("DELETE: %d", code)
	}
	if code := del(t, ts.URL+loc, "secret"); code != http.StatusNotFound {
		t.Fatalf("second DELETE: %d", code)
	}
	if n := srv.Sessions(); n != 0 {
		t.Fatalf("sessions after DELETE %d", n)
	}
}

// A viewer that closes its peer connection before DELETE still gets 200.
func TestDeleteAfterPeerClosed(t *testing.T) {
	q, stop := source(t)
	defer stop()
	srv := &Server{Options: lanOptions, Open: func(string) (av.DemuxCloser, error) { return q.DelayedGopCount(1), nil }}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	v, offer := newViewer(t)
	res := post(t, ts.URL+"/cam", "", offer)
	answer, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST: %d", res.StatusCode)
	}
	v.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)})
	select {
	case <-v.tracks:
	case <-time.After(10 * time.Second):
		t.Fatal("no track")
	}
	v.pc.Close()
	deadline := time.Now().Add(5 * time.Second)
	for srv.Sessions() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := srv.Sessions(); n != 0 {
		t.Fatalf("sessions after peer close %d", n)
	}
	if code := del(t, ts.URL+res.Header.Get("Location"), ""); code != http.StatusOK {
		t.Fatalf("DELETE after peer close: %d", code)
	}
}

// Audio the stream cannot send is answered inactive, so the player does not
// wait for it.
func TestUnusedSectionInactive(t *testing.T) {
	aac, _ := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 4, ChannelConfig: 2,
	})
	q := pubsub.NewQueue()
	q.WriteHeader([]av.CodecData{h264Codec(), aac})
	srv := &Server{Options: lanOptions, Open: func(string) (av.DemuxCloser, error) { return q.Latest(), nil }}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	v, offer := newViewer(t)
	res := post(t, ts.URL+"/cam", "", offer)
	answer, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("POST: %d", res.StatusCode)
	}
	video, audio, ok := strings.Cut(string(answer), "\r\nm=audio")
	if !ok || !strings.Contains(video, "a=sendonly") || !strings.Contains(audio, "a=inactive") || strings.Contains(audio, "a=sendonly") {
		t.Fatalf("answer:\n%s", answer)
	}
	if err := v.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}
}

func TestInactiveUnused(t *testing.T) {
	in := "v=0\r\nm=video 9 X 96\r\na=msid:vdk video\r\na=sendonly\r\nm=audio 9 X 8\r\na=sendonly\r\nm=application 9 X\r\na=sendrecv\r\n"
	want := "v=0\r\nm=video 9 X 96\r\na=msid:vdk video\r\na=sendonly\r\nm=audio 9 X 8\r\na=inactive\r\nm=application 9 X\r\na=sendrecv\r\n"
	if got := inactiveUnused(in); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestRequests(t *testing.T) {
	srv := &Server{Options: lanOptions, Open: func(string) (av.DemuxCloser, error) { return nil, ErrNotFound }}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/cam", strings.NewReader("v=0"))
	req.Header.Set("Content-Type", "application/json")
	res, _ := http.DefaultClient.Do(req)
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("json body: %d", res.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPatch, ts.URL+"/cam/1", strings.NewReader(""))
	res, _ = http.DefaultClient.Do(req)
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PATCH: %d", res.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodOptions, ts.URL+"/cam", nil)
	res, _ = http.DefaultClient.Do(req)
	if res.StatusCode != http.StatusNoContent || res.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(res.Header.Get("Access-Control-Expose-Headers"), "Location") {
		t.Fatalf("OPTIONS: %d %v", res.StatusCode, res.Header)
	}
}

func TestNoTracks(t *testing.T) {
	q := pubsub.NewQueue()
	aac, _ := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 4, ChannelConfig: 2,
	})
	q.WriteHeader([]av.CodecData{aac})
	srv := &Server{Options: lanOptions, Open: func(string) (av.DemuxCloser, error) { return q.Latest(), nil }}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	_, offer := newViewer(t)
	res := post(t, ts.URL+"/cam", "", offer)
	res.Body.Close()
	if res.StatusCode != http.StatusNotAcceptable {
		t.Fatalf("AAC only: %d", res.StatusCode)
	}
	if n := srv.Sessions(); n != 0 {
		t.Fatalf("sessions %d", n)
	}
}
