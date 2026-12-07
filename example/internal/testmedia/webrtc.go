package testmedia

import (
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// WebRTCPlay acts as a browser: it offers to receive one video and one
// audio track, hands the offer to signal, applies the answer it returns
// and waits until want tracks delivered an RTP packet. It returns the MIME
// types of the tracks that delivered media within the timeout.
func WebRTCPlay(t testing.TB, signal func(offer string) (answer string, err error), want int, timeout time.Duration) []string {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
	}
	got := make(chan string, 2)
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if _, _, err := tr.ReadRTP(); err == nil {
			got <- tr.Codec().MimeType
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
	answer, err := signal(pc.LocalDescription().SDP)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	var mimes []string
	deadline := time.After(timeout)
	for len(mimes) < want {
		select {
		case m := <-got:
			mimes = append(mimes, m)
		case <-deadline:
			return mimes
		}
	}
	return mimes
}
