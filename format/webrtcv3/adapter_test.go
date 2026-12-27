package webrtc

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v3"
)

var (
	testSPS, _ = hex.DecodeString("6764001fac2b402802dd80880000030008000003019478c1955000") // High 3.1
	testPPS    = []byte{0x68, 0xee, 0x3c, 0xb0}
)

func avcc(nalus ...[]byte) (b []byte) {
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return
}

// safariPeer is a receiving peer offering H.264 as Safari on iOS does:
// Constrained High 640c1f first, then Constrained Baseline, the mode 0
// payload types before mode 1.
func safariPeer(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	m := &webrtc.MediaEngine{}
	for i, f := range []string{
		"level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=640c1f",
		"level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42e01f",
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640c1f",
		"level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	} {
		if err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: f},
			PayloadType:        webrtc.PayloadType(96 + i),
		}, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	return pc
}

// TestSafariOffer (issue #80): the answer to a Safari-like offer keeps
// only packetization-mode=1, the payload type pion sends with, so FU-A
// packets are allowed, and a key frame and the two slices of a P frame,
// sent as packets of one time each as the RTSP client does, arrive as
// whole frames: SPS, PPS and IDR at one timestamp, both slices at the next
// one, one marker bit per frame, timestamps 40 ms (3600) apart.
func TestSafariOffer(t *testing.T) {
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	peer := safariPeer(t)
	defer peer.Close()
	got := make(chan *rtp.Packet, 100)
	peer.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			got <- p
		}
	})
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	peer.SetLocalDescription(offer)
	<-gathered
	m := NewMuxer(Options{})
	defer m.Close()
	answer64, err := m.WriteHeader([]av.CodecData{cd}, base64.StdEncoding.EncodeToString([]byte(peer.LocalDescription().SDP)))
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := base64.StdEncoding.DecodeString(answer64)
	if strings.Contains(string(answer), "packetization-mode=0") || !strings.Contains(string(answer), "packetization-mode=1;profile-level-id=640c1f") {
		t.Fatalf("answer:\n%s", answer)
	}
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		// ICE connected is not enough: until DTLS is up on both sides
		// the packets are lost
		m.mu.Lock()
		status := m.status
		m.mu.Unlock()
		if status == webrtc.ICEConnectionStateConnected && m.pc.ConnectionState() == webrtc.PeerConnectionStateConnected &&
			peer.ConnectionState() == webrtc.PeerConnectionStateConnected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	idr := []byte{0x65, 0x88, 0x84, 0x00, 0x33}
	slice1, slice2 := []byte{0x41, 0x9a, 0x01}, []byte{0x41, 0x9a, 0x02}
	for _, p := range []av.Packet{
		{IsKeyFrame: true, Data: avcc(idr), Time: 0},
		{Data: avcc(slice1), Time: 40 * time.Millisecond, Duration: 40 * time.Millisecond},
		{Data: avcc(slice2), Time: 40 * time.Millisecond},
		{Data: avcc(slice1), Time: 80 * time.Millisecond, Duration: 40 * time.Millisecond},
	} {
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	var pkts []*rtp.Packet
	timeout := time.After(5 * time.Second)
	for len(pkts) < 3 {
		select {
		case p := <-got:
			pkts = append(pkts, p)
		case <-timeout:
			t.Fatalf("got %d RTP packets", len(pkts))
		}
	}
	// STAP-A (SPS, PPS) + IDR at t0 with marker on the IDR; the two slices
	// at t0+3600, marker on the second only.
	if pkts[0].Payload[0]&0x1f != 24 || pkts[0].Marker || pkts[1].Payload[0]&0x1f != 5 || !pkts[1].Marker || pkts[0].Timestamp != pkts[1].Timestamp {
		t.Fatalf("key frame packets: %v / %v", pkts[0], pkts[1])
	}
	select {
	case p := <-got:
		pkts = append(pkts, p)
	case <-timeout:
		t.Fatal("no second slice")
	}
	if pkts[2].Marker || !pkts[3].Marker || pkts[2].Timestamp != pkts[3].Timestamp || pkts[2].Timestamp-pkts[0].Timestamp != 3600 {
		t.Fatalf("P frame packets: %v / %v", pkts[2], pkts[3])
	}
}

func TestDroppedPacketsKeepPeerOpen(t *testing.T) {
	for _, state := range []webrtc.ICEConnectionState{webrtc.ICEConnectionStateNew, webrtc.ICEConnectionStateChecking, webrtc.ICEConnectionStateConnected, webrtc.ICEConnectionStateCompleted} {
		t.Run(state.String(), func(t *testing.T) {
			m := NewMuxer(Options{})
			defer m.Close()
			m.status = state
			m.streams[0] = &Stream{codec: h264parser.CodecData{}}
			for range 2 {
				if err := m.WritePacket(av.Packet{Data: []byte{0, 0}}); err != nil {
					t.Fatalf("dropped packet closed peer: %v", err)
				}
			}
		})
	}
}
