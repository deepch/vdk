// Package webrtc retains the original base64 SDP API on top of webrtcv4.
package webrtc

import (
	"errors"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/webrtcv4"
	"github.com/pion/webrtc/v4"
)

var (
	ErrorNotFound          = errors.New("stream not found")
	ErrorCodecNotSupported = errors.New("codec not supported")
	ErrorClientOffline     = errors.New("client offline")
	Label                  = "track_"
)

type Muxer struct {
	peer     *webrtcv4.Muxer
	activity chan struct{}
	streams  map[int8]*Stream
}

type Stream struct{ codec av.CodecData }

func NewMuxer() *Muxer {
	m := &Muxer{activity: make(chan struct{}, 1), streams: make(map[int8]*Stream)}
	m.peer = webrtcv4.NewMuxerWithStream(webrtcv4.Options{
		ICEServers: []string{"stun:stun.l.google.com:19302"},
	}, Label, m.configure)
	go m.watch()
	return m
}

func (m *Muxer) configure(pc *webrtc.PeerConnection) {
	pc.OnICEConnectionStateChange(func(_ webrtc.ICEConnectionState) {
		if pc.ICEConnectionState() == webrtc.ICEConnectionStateDisconnected {
			go m.Close()
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(webrtc.DataChannelMessage) {
			select {
			case m.activity <- struct{}{}:
			default:
			}
		})
	})
}

func (m *Muxer) watch() {
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-m.peer.Done():
			return
		case <-timer.C:
			m.Close()
			return
		case <-m.activity:
			timer.Reset(5 * time.Second)
		}
	}
}

func (m *Muxer) WriteHeader(streams []av.CodecData, sdp64 string) (string, error) {
	if len(streams) == 0 {
		return "", ErrorNotFound
	}
	answer, err := m.peer.WriteHeader(streams, sdp64)
	if errors.Is(err, webrtcv4.ErrNoTracks) {
		return "", ErrorCodecNotSupported
	}
	if err != nil {
		return "", err
	}
	for i, c := range streams {
		m.streams[int8(i)] = &Stream{codec: c}
	}
	return answer, nil
}

func (m *Muxer) WritePacket(pkt av.Packet) error {
	if m.peer.Err() != nil {
		return ErrorClientOffline
	}
	select {
	case <-m.peer.Connected():
	default:
		return nil
	}
	stream, ok := m.streams[pkt.Idx]
	if !ok {
		return ErrorNotFound
	}
	if stream.codec.Type() != av.H264 {
		return ErrorCodecNotSupported
	}
	if err := m.peer.WritePacket(pkt); err != nil {
		return ErrorClientOffline
	}
	return nil
}

func (m *Muxer) WaitCloser()  { <-m.peer.Done() }
func (m *Muxer) Close() error { return m.peer.Close() }
