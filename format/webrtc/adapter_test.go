package webrtc_test

import (
	"encoding/base64"
	"encoding/hex"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	legacy "github.com/deepch/vdk/format/webrtc"
	"github.com/pion/webrtc/v4"
)

func TestCloseAndErrors(t *testing.T) {
	m := legacy.NewMuxer()
	if _, err := m.WriteHeader(nil, ""); err != legacy.ErrorNotFound {
		t.Fatal(err)
	}
	if _, err := m.WriteHeader([]av.CodecData{h264parser.CodecData{}}, "!"); err == nil {
		t.Fatal("accepted invalid SDP")
	}
	for i := 0; i < 2; i++ {
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
	}
	m.WaitCloser()
	if err := m.WritePacket(av.Packet{}); err != legacy.ErrorClientOffline {
		t.Fatal(err)
	}
}

func TestLegacyH264(t *testing.T) {
	sps, _ := hex.DecodeString("6764001fac2b402802dd80880000030008000003019478c1955000")
	c, err := h264parser.NewCodecDataFromSPSAndPPS(sps, []byte{0x68, 0xee, 0x3c, 0xb0})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	if _, err = viewer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 1)
	viewer.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			if len(p.Payload) > 0 && p.Payload[0]&31 == 5 {
				received <- tr.StreamID()
				return
			}
		}
	})
	offer, err := viewer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(viewer)
	if err = viewer.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	m := legacy.NewMuxer()
	defer m.Close()
	answer, err := m.WriteHeader([]av.CodecData{c}, base64.StdEncoding.EncodeToString([]byte(viewer.LocalDescription().SDP)))
	if err != nil {
		t.Fatal(err)
	}
	sdp, err := base64.StdEncoding.DecodeString(answer)
	if err != nil {
		t.Fatal(err)
	}
	if err = viewer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(sdp)}); err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(10 * time.Second)
	var pts time.Duration
	for {
		select {
		case id := <-received:
			if id != legacy.Label {
				t.Fatalf("stream ID %q", id)
			}
			if err := m.WritePacket(av.Packet{Idx: 1}); err != legacy.ErrorNotFound {
				t.Fatal(err)
			}
			return
		case <-timeout:
			t.Fatal("no H264 IDR")
		case <-tick.C:
			pts += 40 * time.Millisecond
			if err = m.WritePacket(av.Packet{Time: pts, IsKeyFrame: true, Data: []byte{0, 0, 0, 3, 0x65, 0x88, 0x84}}); err != nil {
				t.Fatal(err)
			}
		}
	}
}
