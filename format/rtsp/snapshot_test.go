package rtsp

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

const snapshotDate = "Date: Sun, 06 Nov 1994 08:49:37 GMT\r\n"

func TestSnapshotPlay(t *testing.T) {
	body := handshakeSDP + "a=control:t?id=secret\r\n" + strings.TrimPrefix(handshakeSDP, "v=0\r\n") + "a=control:t?id=2\r\n"
	info := "RTP-Info: url=rtsp://user:secret@CAM:554/base/t?id=secret;seq=65535;rtptime=4294967295\r\nRTP-Info: url=t?id=2;seq=0;rtptime=0\r\n"
	c, _ := authClient(
		challengeReply(1, "Basic realm=\"test\""),
		handshakeReply(200, "2", "Content-Base: rtsp://cam/base/\r\n"+snapshotDate, body),
		handshakeReply(200, "3", snapshotDate, ""),
		"RTSP/1.0 200 OK\r\n\r\n",
		handshakeReply(100, "5", snapshotDate, ""), handshakeReply(200, "4", snapshotDate, ""),
		handshakeReply(200, "5", info, ""),
		handshakeReply(200, "6", snapshotDate, ""),
		handshakeReply(455, "7", snapshotDate, ""),
		handshakeReply(200, "8", "CSeq: 8\r\n", ""),
		handshakeReply(200, "9", "", ""),
	)
	c.snapshots = new(snapshotStore)
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Snapshot(); ok {
		t.Fatal("published 401")
	}
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.Setup([]int{1, 0}); err != nil {
		t.Fatal(err)
	}
	s, ok := c.Snapshot()
	if !ok || s.Last.CSeq != 3 || s.Last.Method != "SETUP" || !s.Last.HasDate || s.Last.Date.Year() != 1994 || s.Tracks != nil {
		t.Fatal(s)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	s, ok = c.Snapshot()
	if !ok || s.Last != s.Play || s.Play.CSeq != 5 || s.Play.HasDate || len(s.Tracks) != 2 || strings.Contains(fmt.Sprint(s), "secret") {
		t.Fatal(s)
	}
	zero := TrackSnapshot{HasSeq: true, HasRTPTime: true}
	if s.Tracks[0] != zero || s.Tracks[1] != (TrackSnapshot{HasSeq: true, HasRTPTime: true, Seq: 65535, RTPTime: 4294967295}) {
		t.Fatal(s)
	}
	s.Tracks[0].Seq = 4
	clone, err := c.HandleCodecDataChange()
	if err != nil {
		t.Fatal(err)
	}
	if err := clone.Options(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := clone.Play(); err == nil {
			t.Fatal("accepted invalid PLAY")
		}
	}
	s, _ = c.Snapshot()
	if s.Last.CSeq != 6 || !s.Last.HasDate || s.Play.CSeq != 5 || s.Tracks[0] != zero {
		t.Fatal(s)
	}
	if err := clone.Play(); err != nil {
		t.Fatal(err)
	}
	s, _ = c.Snapshot()
	if s.Play.CSeq != 9 || s.Last.HasDate || s.Tracks[0] != (TrackSnapshot{}) || s.Tracks[1] != (TrackSnapshot{}) {
		t.Fatal(s)
	}
}

func TestSnapshotAmbiguous(t *testing.T) {
	c := Client{setupURIs: []string{"rtsp://cam/a", "rtsp://cam:554/a", "rtsp://cam/b", "rtsp://cam/c"}}
	tracks := make([]TrackSnapshot, 4)
	c.readRTPInfo([]string{"url=rtsp://cam/a;seq=1,seq=3,url=rtsp://cam/b;seq=0,url=rtsp://cam/b;seq=1,url=rtsp://cam/c;seq=65536;rtptime=4"}, tracks)
	for _, v := range tracks[:3] {
		if v != (TrackSnapshot{}) {
			t.Fatal(tracks)
		}
	}
	if tracks[3] != (TrackSnapshot{HasRTPTime: true, RTPTime: 4}) {
		t.Fatal(tracks)
	}
}

func TestSnapshotSetupFallback(t *testing.T) {
	c, _ := authClient(handshakeReply(200, "1", "", handshakeSDP), challengeReply(2, "Basic realm=\"test\""), handshakeReply(461, "3", snapshotDate, ""), "RTSP/1.0 200 OK\r\n\r\n")
	c.snapshots = new(snapshotStore)
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.SetupAll(); err != nil {
		t.Fatal(err)
	}
	defer c.udp.close()
	if s, ok := c.Snapshot(); !ok || s.Last.CSeq != 1 || s.Last.HasDate {
		t.Fatal(s)
	}
}

func TestSnapshotRedirect(t *testing.T) {
	target, _ := redirectServer(t, []string{"403 Forbidden\r\n\r\n", "403 Forbidden\r\n\r\n"})
	source, _ := redirectServer(t, []string{"200 OK\r\n" + snapshotDate + "\r\n", moved(target + "/new")})
	c := redirectDial(t, source)
	if err := c.Options(); err != nil {
		t.Fatal(err)
	}
	if s, ok := c.Snapshot(); !ok || !s.Last.HasDate {
		t.Fatal(s)
	}
	if _, err := c.Describe(); err == nil {
		t.Fatal("expected refusal")
	}
	if s, ok := c.Snapshot(); ok {
		t.Fatal(s)
	}
}

func TestSnapshotReconnect(t *testing.T) {
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		b := block(0, 8, true, 1, 0, []byte{1})
		binary.BigEndian.PutUint32(b[12:], uint32(n-1))
		reconnectMedia(c, reconnectAudio, b)
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond})
	defer r.Close()
	if _, ok := r.Snapshot(); ok {
		t.Fatal("premature publication")
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if s, ok := r.Snapshot(); ok {
				if len(s.Tracks) != 1 || s.Play.Method != "PLAY" {
					t.Error(s)
					return
				}
				s.Tracks[0].SSRC = 99
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for i := range 2 {
		if _, err := r.ReadPacket(); err != nil {
			t.Fatal(err)
		}
		s, ok := r.Snapshot()
		if !ok || !s.Tracks[0].HasSSRC || s.Tracks[0].SSRC != uint32(i) {
			t.Fatal(s)
		}
	}
	r.Close()
	if _, ok := r.Snapshot(); ok {
		t.Fatal("snapshot after close")
	}
}

func TestSnapshotRoutedPlay(t *testing.T) {
	body := "v=0\r\n" + reconnectAudio
	base, _ := redirectServer(t, []string{
		"200 OK\r\n\r\n",
		fmt.Sprintf("200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body),
		"200 OK\r\nSession: ok\r\n\r\n",
		"200 OK\r\n" + snapshotDate + "RTP-Info: url=a;seq=7\r\n\r\n",
		"100 Continue\r\n\r\n" + handshakeReply(200, "4", snapshotDate, "") + handshakeReply(200, "5", "Date: invalid\r\nRTP-Info: url=a;rtptime=0\r\n", ""),
	})
	c := redirectDial(t, base)
	c.RtpKeepAliveTimeout = time.Hour
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			s, ok := c.Snapshot()
			if ok && s.Play.Method != "" {
				if len(s.Tracks) != 1 || s.Play.HasDate != s.Tracks[0].HasSeq {
					t.Error(s)
					return
				}
				s.Tracks[0].HasSeq = false
			}
		}
	}()
	defer func() { close(stop); <-done }()
	if _, err := c.Streams(); err != nil {
		t.Fatal(err)
	}
	if s, ok := c.Snapshot(); !ok || !s.Play.HasDate || s.Tracks[0].Seq != 7 {
		t.Fatal(s)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	if s, ok := c.Snapshot(); !ok || s.Play.CSeq != 5 || s.Play.HasDate || s.Tracks[0] != (TrackSnapshot{HasRTPTime: true}) {
		t.Fatal(s)
	}
}
