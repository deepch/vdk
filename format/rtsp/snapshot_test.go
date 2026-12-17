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

func TestSnapshotQuerySeparators(t *testing.T) {
	for _, suffix := range []string{",b", ";b=2", "%2Cb", "%3Bb=2", ",b;seq=77;rtptime=88", "%2Cb%3Bseq=77%3Brtptime=88"} {
		t.Run(suffix, func(t *testing.T) {
			short := "t?id=a"
			long := short + suffix
			body := handshakeSDP + "a=control:" + short + "\r\n" + strings.TrimPrefix(handshakeSDP, "v=0\r\n") + "a=control:" + long + "\r\n"
			info := "RTP-Info: url=" + short + ";seq=3;rtptime=4, url=rtsp://cam/live/" + long + ";seq=0;rtptime=0\r\n"
			c, _ := authClient(handshakeReply(200, "1", "", body), handshakeReply(200, "2", "", ""), handshakeReply(200, "3", "", ""), handshakeReply(200, "4", info, ""))
			c.snapshots = new(snapshotStore)
			if _, err := c.Describe(); err != nil {
				t.Fatal(err)
			}
			if err := c.Setup([]int{1, 0}); err != nil {
				t.Fatal(err)
			}
			if err := c.Play(); err != nil {
				t.Fatal(err)
			}
			s, ok := c.Snapshot()
			if !ok || len(s.Tracks) != 2 || s.Tracks[0] != (TrackSnapshot{HasSeq: true, HasRTPTime: true}) || s.Tracks[1] != (TrackSnapshot{Seq: 3, RTPTime: 4, HasSeq: true, HasRTPTime: true}) {
				t.Fatal(s)
			}
		})
	}
}

func TestSnapshotQueryFields(t *testing.T) {
	const base = "rtsp://cam/t?id=a"
	for _, tc := range []struct {
		name  string
		uris  []string
		value string
	}{
		{"no metadata", []string{base + ";seq=8;rtptime=9"}, base + ";seq=8;rtptime=9"},
		{"ambiguous", []string{base, base + ";seq=8"}, base + ";seq=8;rtptime=9"},
		{"unknown extension", []string{base}, base + ";b=2;seq=8;rtptime=9"},
		{"embedded URL", []string{base + ",url=rtsp://cam/b;seq=9", "rtsp://cam/b"}, base + ",url=rtsp://cam/b;seq=9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Client{setupURIs: tc.uris}
			tracks := make([]TrackSnapshot, len(tc.uris))
			c.readRTPInfo([]string{"url=" + tc.value}, tracks)
			for _, v := range tracks {
				if v != (TrackSnapshot{}) {
					t.Fatal(tracks)
				}
			}
		})
	}
}

func TestSnapshotQueryExact(t *testing.T) {
	const base = "rtsp://cam/t?id=a"
	for _, pair := range [][2]string{{",b", "%2Cb"}, {";b", "%3Bb"}, {";id=2", ";id=20"}, {",url=rtsp://cam/x;seq=5", ",url=rtsp://cam/x;seq=50"}} {
		c := Client{setupURIs: []string{base + pair[0], base + pair[1]}}
		tracks := make([]TrackSnapshot, 2)
		c.readRTPInfo([]string{"url=" + c.setupURIs[1] + ";seq=0,url=" + c.setupURIs[0] + ";rtptime=0"}, tracks)
		if tracks[0] != (TrackSnapshot{HasRTPTime: true}) || tracks[1] != (TrackSnapshot{HasSeq: true}) {
			t.Errorf("%v: %v", pair, tracks)
		}
	}
}

func TestSnapshotMalformedNeighbor(t *testing.T) {
	const a = "url=rtsp://cam/a;seq=0"
	const b = "url=rtsp://cam/b;rtptime=0"
	for _, header := range []string{
		a + ",seq=3," + b,
		b + ",rtptime=3," + a,
		a + ",broken,seq=3;rtptime=7," + b,
		b + ",,url=;seq=3," + a,
	} {
		for _, reverse := range []bool{false, true} {
			c := Client{setupURIs: []string{"rtsp://cam/a", "rtsp://cam/b"}}
			want := [2]TrackSnapshot{{HasSeq: true}, {HasRTPTime: true}}
			if reverse {
				c.setupURIs[0], c.setupURIs[1] = c.setupURIs[1], c.setupURIs[0]
				want[0], want[1] = want[1], want[0]
			}
			var got [2]TrackSnapshot
			c.readRTPInfo([]string{header}, got[:])
			if got != want {
				t.Errorf("%q with %v: got %+v, want %+v", header, c.setupURIs, got, want)
			}
		}
	}
}

func TestSnapshotAmbiguousNeighbor(t *testing.T) {
	c := Client{setupURIs: []string{"rtsp://cam/a", "rtsp://cam/a;seq=0,seq=3", "rtsp://cam/b"}}
	var got [3]TrackSnapshot
	c.readRTPInfo([]string{"url=rtsp://cam/a;seq=0,seq=3;rtptime=4,url=rtsp://cam/b;rtptime=0"}, got[:])
	if got != ([3]TrackSnapshot{{}, {}, {HasRTPTime: true}}) {
		t.Fatal(got)
	}
}

func TestSnapshotBareQueryCompetitor(t *testing.T) {
	const base = "rtsp://cam/t?id=a"
	for _, prefix := range []string{";seq=8", ";rtptime=8", ";seq=0;rtptime=0", ";rtptime=0;seq=", ";seq=0;rtptime=", ";rtptime=8;seq=0", ";seq=;rtptime=0", ";rtptime=;seq=0"} {
		for _, suffix := range []string{",x", ",x,y", ",x;z=1", ",url=rtsp://cam/x"} {
			long := base + prefix + suffix
			for _, fields := range []string{"", ";seq=", ";rtptime=", ";seq=0", ";rtptime=0", ";"} {
				for _, neighbor := range []string{",broken,", ",,", ",seq=3;rtptime=4,", ",url=;seq=9,", ","} {
					checkQueryCompetitor(t, base, long, fields+neighbor)
				}
			}
		}
	}
}

// Neither competing URL may claim metadata. The independent track must
// keep exactly its own zero value in either SETUP order.
func checkQueryCompetitor(t *testing.T, short, long, trailer string) {
	t.Helper()
	const independent = "rtsp://cam/b"
	for _, zero := range []string{"rtptime", "seq"} {
		header := "url=" + long + trailer + "url=" + independent + ";" + zero + "=0"
		want := [3]TrackSnapshot{{}, {}, {HasSeq: zero == "seq", HasRTPTime: zero == "rtptime"}}
		for _, uris := range [][]string{{short, long, independent}, {long, short, independent}} {
			c := Client{setupURIs: uris}
			var got [3]TrackSnapshot
			c.readRTPInfo([]string{header}, got[:])
			if got != want {
				t.Errorf("%q with %v: got %+v", header, uris, got)
			}
		}
	}
}

func TestSnapshotUniqueQueryFields(t *testing.T) {
	const base = "rtsp://cam/t?id=a"
	for _, tc := range []struct {
		suffix, entry string
		want          [2]TrackSnapshot
	}{
		{",x", ",x;seq=0;rtptime=", [2]TrackSnapshot{{}, {HasSeq: true}}},
		{";x", ";x;seq=;rtptime=0", [2]TrackSnapshot{{}, {HasRTPTime: true}}},
		{";seq=0,x", ";seq=0,xy", [2]TrackSnapshot{{HasSeq: true}, {}}},
		{";rtptime=0,x", ";rtptime=0,x%2Cy", [2]TrackSnapshot{{HasRTPTime: true}, {}}},
	} {
		header := "url=" + base + tc.entry + ",broken"
		for _, reverse := range []bool{false, true} {
			c := Client{setupURIs: []string{base, base + tc.suffix}}
			want := tc.want
			if reverse {
				c.setupURIs[0], c.setupURIs[1] = c.setupURIs[1], c.setupURIs[0]
				want[0], want[1] = want[1], want[0]
			}
			var got [2]TrackSnapshot
			c.readRTPInfo([]string{header}, got[:])
			if got != want {
				t.Errorf("%q with %v: got %+v, want %+v", header, c.setupURIs, got, want)
			}
		}
	}
}
