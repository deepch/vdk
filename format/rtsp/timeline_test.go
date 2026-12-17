package rtsp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"net/textproto"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/rtcp"
)

func TestTimelinePlay(t *testing.T) {
	body := handshakeSDP + "a=control:a\r\n" + strings.TrimPrefix(handshakeSDP, "v=0\r\n") + "a=control:b\r\n"
	c, _ := authClient(
		handshakeReply(200, "1", "", body),
		handshakeReply(200, "2", "", ""),
		handshakeReply(200, "3", "", ""),
		handshakeReply(200, "4", "RTP-Info: url=a;rtptime=0,url=b;rtptime=4294967295\r\n", ""),
		handshakeReply(200, "5", "", ""),
	)
	c.snapshots = new(snapshotStore)
	c.SyncAV = true
	if _, err := c.Describe(); err != nil {
		t.Fatal(err)
	}
	if err := c.Setup([]int{1, 0}); err != nil {
		t.Fatal(err)
	}
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	p := feed(t, c, block(1, 8, true, 1, 799, []byte{1}), block(0, 8, true, 1, 0, []byte{1}))
	if p[0].Time-p[1].Time != 100*time.Millisecond {
		t.Fatalf("offset %v, want 100ms, snapshot %+v", p[0].Time-p[1].Time, c.snapshots.Load().Tracks)
	}
	old := c.timeline
	if err := c.Play(); err != nil {
		t.Fatal(err)
	}
	if old == c.timeline || c.timeline.tracks[1].info.HasRTPTime {
		t.Fatal("stale PLAY")
	}
	if got := feed(t, c, block(1, 8, true, 2, 900, []byte{2}))[0].Time; got != 0 {
		t.Fatal(got)
	}
}

func timelineClient() *Client {
	c := testClient()
	c.SyncAV = true
	c.setupIdx = []int{0, 1}
	c.startTimeline(make([]TrackSnapshot, 2))
	return c
}

func compound(i int, id, ts uint32, ntp uint64) []byte {
	b, err := rtcp.Marshal([]rtcp.Packet{&rtcp.ReceiverReport{}, &rtcp.SenderReport{SSRC: id, RTPTime: ts, NTPTime: ntp}})
	if err != nil {
		panic(err)
	}
	return append([]byte{'$', byte(2*i + 1), byte(len(b) >> 8), byte(len(b))}, b...)
}

const epoch = 100 << 32

func TestTimelineCompound(t *testing.T) {
	for _, rate := range []int{8000, 44100, 48000} {
		c := timelineClient()
		c.streams[1].Sdp.TimeScale = rate
		p := feed(t, c, compound(0, 0, ^uint32(0), epoch), compound(1, 0, 0, epoch+1<<30),
			compound(1, 42, 0, epoch+5<<32), []byte{'$', 3, 0, 2, 0, 0},
			block(0, 96, true, 1, ^uint32(0), idrSlice1), block(1, 8, true, 1, uint32(rate/2), []byte{1}),
			block(0, 96, true, 2, 89999, pSlice), block(0, 96, true, 3, 80999, pSlice))
		if len(p) != 4 {
			t.Fatal(p)
		}
		for i, want := range []time.Duration{0, 750 * time.Millisecond, time.Second, 900 * time.Millisecond} {
			var duration time.Duration
			if i == 1 && rate == 8000 {
				duration = time.Second / 8000
			}
			if p[i].Time != want || p[i].CompositionTime != 0 || p[i].Duration != duration {
				t.Fatal(i, p[i])
			}
		}
	}
	if ntpDelta(1<<30, ^uint64(0)-(1<<30)+1) != 500*time.Millisecond {
		t.Fatal("era wrap")
	}
}

func TestTimelineBridge(t *testing.T) {
	c := timelineClient()
	c.timeline.tracks[0].info = TrackSnapshot{HasRTPTime: true}
	a := block(1, 8, true, 1, 0, []byte{1})
	p := feed(t, c, compound(1, 0, 0, epoch), a, block(0, 96, true, 1, 90000, idrSlice1))
	if c.timeline.linked || p[0].Time != 0 || p[1].Time != time.Second {
		t.Fatal(p)
	}
	p = feed(t, c, compound(0, 0, 90000, epoch), block(1, 8, true, 2, 8000, []byte{2}))
	if !c.timeline.linked || p[0].Time != 1050*time.Millisecond {
		t.Fatal(p)
	}
	// Reports for another source must not reset an active clock.
	feed(t, c, compound(1, 5, 0, epoch+2<<32))
	binary.BigEndian.PutUint32(a[12:], 5)
	p = feed(t, c, a, block(1, 8, true, 4, 0, []byte{4}))
	if len(p) != 1 || p[0].Time != 3*time.Second {
		t.Fatal(p)
	}
}

func TestTimelineProbe(t *testing.T) {
	data := bytes.Join([][]byte{
		block(1, 8, true, 1, 0, []byte{1}), compound(1, 0, 0, epoch+1<<31),
		compound(0, 0, 0, epoch), block(0, 96, false, 1, 0, udpTestSPS),
		block(0, 96, false, 2, 0, udpTestPPS), block(0, 96, true, 3, 0, idrSlice1),
		block(0, 96, true, 4, 3600, pSlice)}, nil)
	c := probeClient(t, data)
	c.SyncAV = true
	c.startTimeline([]TrackSnapshot{{HasRTPTime: true}, {}})
	if _, err := c.Streams(); err != nil {
		t.Fatal(err)
	}
	clone, err := c.HandleCodecDataChange()
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{500 * time.Millisecond, 0, 40 * time.Millisecond} {
		p, err := clone.ReadPacket()
		if err != nil || p.Time != want {
			t.Fatal(i, p, err)
		}
	}
}

func TestTimelineUDP(t *testing.T) {
	c := timelineClient()
	u := newUDPTransport(net.IPv4(127, 0, 0, 1))
	c.udp = u
	u.reports = make(chan udpPacket, 2)
	defer u.close()
	r, s, err := u.listenPair()
	if err != nil {
		t.Fatal(err)
	}
	u.start(1, r, s, 0, 0)
	send := func(dst *net.UDPConn, data []byte) {
		t.Helper()
		if _, err := r.WriteToUDP(data, &net.UDPAddr{IP: u.server, Port: dst.LocalAddr().(*net.UDPAddr).Port}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() {
		until := time.Now().Add(time.Second)
		for len(u.reports) < 2 {
			if time.Now().After(until) {
				t.Fatal("no RTCP")
			}
			time.Sleep(time.Millisecond)
		}
	}
	for range 4 {
		send(s, compound(1, 0, 0, epoch)[4:])
	}
	wait()
	if err := u.discardBeforePlay(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(u.reports) != 0 {
		t.Fatal("stale SR")
	}
	for range 4 {
		send(s, compound(1, 0, 0, epoch+1<<31)[4:])
	}
	wait()
	c.RtspTimeout = 10 * time.Millisecond
	var timeout udpTimeout
	if _, err := c.readPacket(); !errors.As(err, &timeout) {
		t.Fatal(err)
	}
	feed(t, c, compound(0, 0, 0, epoch), block(0, 96, true, 1, 0, idrSlice1))
	c.RtspTimeout = time.Second
	send(r, block(1, 8, true, 1, 0, []byte{1})[4:])
	if p, err := c.readPacket(); err != nil || p.Time != 500*time.Millisecond {
		t.Fatal(p, err)
	}
}

func TestTimelineDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := timelineClient()
		p := &playback{blocks: make(chan []byte, 4)}
		c.conn = &connWithTimeout{}
		c.conn.playback.Store(p)
		c.RtspTimeout = time.Second
		go func() {
			for range 3 {
				time.Sleep(300 * time.Millisecond)
				p.blocks <- compound(0, 0, 0, epoch)
			}
		}()
		start := time.Now()
		if _, err := c.readPacket(); !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatal(err, time.Since(start))
		}
	})
}

func TestTimelinePlayBoundary(t *testing.T) {
	p := &playback{blocks: make(chan []byte, 2)}
	if err := p.register(7); err != nil {
		t.Fatal(err)
	}
	p.blocks <- []byte{1}
	p.route(Response{StatusCode: 200, Headers: textproto.MIMEHeader{"Cseq": {"7"}}})
	p.blocks <- []byte{2}
	if _, err := p.waitResponse(7, time.Now().Add(time.Second), true); err != nil || len(p.blocks) != 1 || (<-p.blocks)[0] != 2 {
		t.Fatal(err)
	}
}

func TestTimelineReconnect(t *testing.T) {
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		reconnectMedia(c, reconnectVideo+reconnectAudio,
			compound(0, 0, 0, epoch+uint64(n)<<32), compound(1, 0, 0, epoch+uint64(n)<<32+1<<30),
			block(0, 96, false, 1, 0, udpTestSPS), block(0, 96, false, 2, 0, udpTestPPS),
			block(0, 96, true, 3, 0, idrSlice1), block(1, 8, true, 1, 0, []byte{1}))
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{SyncAV: true, InitialDelay: time.Millisecond})
	defer r.Close()
	for i, want := range []int{0, 250, 251, 501} {
		p, err := r.ReadPacket()
		if err != nil || p.Time != time.Duration(want)*time.Millisecond {
			t.Fatal(i, p, err)
		}
	}
}

func TestTimelineClose(t *testing.T) {
	for _, udp := range []bool{false, true} {
		uri, _ := reconnectServer(t, func(c net.Conn, n int) {
			reconnectMedia(c, reconnectAudio)
			var b [2048]byte
			for {
				if _, err := c.Read(b[:]); err != nil {
					return
				}
			}
		})
		r := NewReconnect(t.Context(), uri, ReconnectOptions{SyncAV: true, TransportUDP: udp, KeepAlive: time.Minute})
		if _, err := r.Streams(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := r.ReadPacket(); done <- err }()
		stop := make(chan struct{})
		go func() {
			defer close(stop)
			for {
				if _, ok := r.Snapshot(); !ok {
					return
				}
			}
		}()
		time.Sleep(time.Millisecond)
		r.Close()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("unexpected media")
			}
		case <-time.After(time.Second):
			t.Fatal("read blocked")
		}
		<-stop
	}
}

func TestTimelineNoReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := timelineClient()
		c.timeline.tracks[0].info = TrackSnapshot{HasSeq: true, Seq: 65535, HasRTPTime: true}
		c.earlyBlocks = [][]byte{block(0, 96, true, 65534, 0, idrSlice1), block(0, 96, true, 0, 180000, idrSlice1), block(1, 8, true, 1, 100, []byte{1})}
		start := time.Now()
		v, err := c.readPacket()
		if err != nil || v.Time != 2*time.Second || time.Now() != start {
			t.Fatal(v, err)
		}
		time.Sleep(50 * time.Millisecond)
		a, err := c.readPacket()
		if err != nil || a.Time-v.Time != 50*time.Millisecond {
			t.Fatal(a, err)
		}
	})
}

func TestTimelineDefault(t *testing.T) {
	c := testClient()
	c.setupIdx = []int{0, 1}
	c.startTimeline([]TrackSnapshot{{HasRTPTime: true}, {HasRTPTime: true}})
	p := feed(t, c, compound(0, 0, 0, epoch), compound(1, 0, 0, epoch+1<<31),
		block(0, 96, true, 1, 90000, idrSlice1), block(1, 8, true, 1, 800, []byte{1}))
	if p[0].Time != 0 || p[1].Time != 0 {
		t.Fatal(p)
	}
}

func TestTimelineStaleReports(t *testing.T) {
	c := timelineClient()
	// Only the four most recent unmatched reports are retained.
	for i := range 5 {
		feed(t, c, compound(1, uint32(i), 0, epoch))
	}
	feed(t, c, block(1, 8, true, 1, 0, []byte{1}))
	s := c.timeline.tracks[1].current
	if s.report.ntp != 0 {
		t.Fatal("evicted SR retained")
	}
	feed(t, c, compound(1, 0, 0, epoch), compound(1, 0, 8000, epoch-1<<32), compound(1, 0, 8000, epoch+10<<32), compound(1, 0, 0, 0))
	if s.report.ntp != epoch {
		t.Fatal(s.report)
	}
}

func TestTimelineReconnectNegative(t *testing.T) {
	uri, _ := reconnectServer(t, func(c net.Conn, n int) {
		// Audio establishes the initial reference but is gated until the IDR.
		reconnectMedia(c, reconnectVideo+reconnectAudio,
			compound(1, 0, 0, epoch+1<<30), compound(0, 0, 0, epoch),
			block(1, 8, true, 1, 0, []byte{1}),
			block(0, 96, false, 1, 0, udpTestSPS), block(0, 96, false, 2, 0, udpTestPPS),
			block(0, 96, true, 3, 0, idrSlice1), block(1, 8, true, 2, 800, []byte{2}))
	})
	r := NewReconnect(t.Context(), uri, ReconnectOptions{SyncAV: true, InitialDelay: time.Millisecond})
	defer r.Close()
	for i, want := range []int{-250, 100, 101, 451} {
		p, err := r.ReadPacket()
		if err != nil || p.Time != time.Duration(want)*time.Millisecond {
			t.Fatal(i, p, err)
		}
	}
}

func TestTimelineRejectedSource(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, skip := range []bool{true, false} {
			synctest.Test(t, func(t *testing.T) {
				c := timelineClient()
				c.SkipErrRtpBlock = skip
				c.RtspTimeout = time.Second
				c.streams[0].ssrc = new(atomic.Uint64)
				p := &playback{blocks: make(chan []byte, 4)}
				c.conn = &connWithTimeout{}
				c.conn.playback.Store(p)
				if udp {
					c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
					defer c.udp.close()
				}
				send := func(b []byte) {
					if udp {
						c.udp.packets <- udpPacket{data: b[4:]}
					} else {
						p.blocks <- b
					}
				}
				send(block(0, 96, true, 1, 0, idrSlice1))
				if _, err := c.readPacket(); err != nil {
					t.Fatal(err)
				}
				clock := c.timeline.tracks[0].current
				go func() {
					for i := 1; i <= 3; i++ {
						time.Sleep(300 * time.Millisecond)
						b := block(0, 96, true, uint16(i+1), uint32(i), []byte{1})
						switch i {
						case 2:
							b[4] |= 0x20
							b[len(b)-1] = 2 // excessive padding
						case 3:
							b = block(0, 96, true, 4, 3, pSlice)
							b[4] = 0 // wrong RTP version
						}
						b[15] = byte(i)
						send(b)
						if !skip {
							return
						}
					}
				}()
				start := time.Now()
				_, err := c.readPacket()
				var timeout udpTimeout
				expired := errors.Is(err, os.ErrDeadlineExceeded)
				if udp {
					expired = errors.As(err, &timeout)
				}
				if skip && (!expired || time.Since(start) != time.Second) {
					t.Errorf("deadline %v after %v", err, time.Since(start))
				}
				if !skip && (err == nil || expired) {
					t.Fatal(err)
				}
				if c.timeline.tracks[0].current != clock || c.timeline.received != 1 || c.streams[0].ssrc.Load() != 1<<32 {
					t.Fatal("rejected RTP changed source or budget")
				}
				send(block(0, 96, true, 5, 90000, pSlice))
				if pkt, err := c.readPacket(); err != nil || pkt.Time != time.Second {
					t.Fatal(pkt, err)
				}
				next := block(0, 96, true, 6, 123, pSlice)
				next[15] = 1
				send(next)
				if _, err := c.readPacket(); err != nil || c.timeline.tracks[0].current.id != 1 || c.streams[0].ssrc.Load() != 1<<32|1 {
					t.Fatal("source switch", err)
				}
			})
		}
	}
}

func TestRejectedRTPSource(t *testing.T) {
	for _, syncAV := range []bool{false, true} {
		c := testClient()
		if syncAV {
			c = timelineClient()
		}
		c.streams[0].ssrc = new(atomic.Uint64)
		c.SkipErrRtpBlock = true
		bad := block(0, 96, true, 1, 123, []byte{1})
		bad[15] = 7
		feed(t, c, bad)
		if c.streams[0].ssrc.Load() != 0 || syncAV && (!c.timeline.start.IsZero() || c.timeline.received != 0) {
			t.Fatal("invalid first source")
		}
		feed(t, c, block(0, 96, true, 2, 0, idrSlice1))
		bad[15] = 0
		feed(t, c, bad)
		if syncAV && (c.timeline.tracks[0].current.last != 0 || c.timeline.received != 1) {
			t.Fatal("invalid timestamp advanced clock")
		}
	}
}

func TestTimelineDamagedSourceSwitch(t *testing.T) {
	for _, udp := range []bool{false, true} {
		c := timelineClient()
		c.SkipErrRtpBlock = true
		if udp {
			c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
			defer c.udp.close()
		}
		if _, ok, err := readRTPBlock(c, block(0, h264PT, true, 1, 0, idrSlice1)); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if _, ok, err := readRTPBlock(c, block(0, h264PT, true, 2, 100, []byte{1})); err != nil || ok || !c.streams[0].auDamaged {
			t.Fatal("expected damaged picture", ok, err)
		}
		// The new source starts at the same timestamp as the damaged picture.
		for i, slice := range [][]byte{idrSlice1, idrSlice2} {
			b := block(0, h264PT, i == 1, uint16(i+1), 100, slice)
			b[15] = 1
			pkt, ok, err := readRTPBlock(c, b)
			if err != nil || ok != (i == 1) || c.streams[0].auDamaged || ok && !bytes.Equal(pkt.Data, avcc(idrSlice1, idrSlice2)) {
				t.Fatalf("slice %d: %+v, %v", i, pkt, err)
			}
		}
	}
}
