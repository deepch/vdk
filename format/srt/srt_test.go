package srt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	gosrt "github.com/datarhei/gosrt"
	"github.com/datarhei/gosrt/packet"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/ts"
)

// fakeConn is a gosrt.Conn that returns chunks of a byte slice, then
// blocks until closed (hold) or returns io.EOF.
type fakeConn struct {
	chunks [][]byte
	hold   bool
	mu     sync.Mutex
	closed chan struct{}
	once   sync.Once
}

func newFakeConn(data []byte, chunk int, hold bool) *fakeConn {
	c := &fakeConn{hold: hold, closed: make(chan struct{})}
	for len(data) > 0 {
		n := min(chunk, len(data))
		c.chunks = append(c.chunks, data[:n])
		data = data[n:]
	}
	return c
}

func (c *fakeConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.chunks) > 0 {
		n := copy(p, c.chunks[0])
		c.chunks = c.chunks[1:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	if c.hold {
		<-c.closed
	}
	return 0, io.EOF
}

func (c *fakeConn) Close() error                       { c.once.Do(func() { close(c.closed) }); return nil }
func (c *fakeConn) ReadPacket() (packet.Packet, error) { return nil, errors.New("unused") }
func (c *fakeConn) Write(p []byte) (int, error)        { return 0, errors.New("unused") }
func (c *fakeConn) WritePacket(packet.Packet) error    { return errors.New("unused") }
func (c *fakeConn) LocalAddr() net.Addr                { return &net.UDPAddr{} }
func (c *fakeConn) RemoteAddr() net.Addr               { return &net.UDPAddr{} }
func (c *fakeConn) SetDeadline(time.Time) error        { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error    { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error   { return nil }
func (c *fakeConn) SocketId() uint32                   { return 1 }
func (c *fakeConn) PeerSocketId() uint32               { return 2 }
func (c *fakeConn) StreamId() string                   { return "fake" }
func (c *fakeConn) Stats(*gosrt.Statistics)            {}
func (c *fakeConn) Version() uint32                    { return 5 }

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// drain reads every packet until the stream ends.
func drain(t *testing.T, c *SRTClient) []av.Packet {
	t.Helper()
	var pkts []av.Packet
	for {
		pkt, err := c.ReadPacket()
		if err != nil {
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("ReadPacket: %v", err)
			}
			return pkts
		}
		pkts = append(pkts, pkt)
	}
}

// checkStream checks the codecs and the packets of a 2-second clip at
// 25 fps with AAC at 48 kHz.
func checkStream(t *testing.T, codecs []av.CodecData, pkts []av.Packet, video av.CodecType, audio bool) {
	t.Helper()
	want := 1
	if audio {
		want = 2
	}
	if len(codecs) != want || codecs[0].Type() != video {
		t.Fatalf("codecs %v, want %v and audio=%v", codecTypes(codecs), video, audio)
	}
	if v, ok := codecs[0].(av.VideoCodecData); !ok || v.Width() != 160 || v.Height() != 120 {
		t.Fatalf("video codec %#v, want 160x120", codecs[0])
	}
	if audio {
		a, ok := codecs[1].(aacparser.CodecData)
		if !ok || a.SampleRate() != 48000 || a.ChannelLayout().Count() != 1 {
			t.Fatalf("audio codec %#v", codecs[1])
		}
	}
	var nv, na, keys int
	var lastV time.Duration
	for i, pkt := range pkts {
		switch pkt.Idx {
		case 0:
			if nv == 0 && !pkt.IsKeyFrame {
				t.Fatal("first video packet is not a key frame")
			}
			if nv > 0 && pkt.Time < lastV {
				t.Fatalf("video DTS goes back at %d: %v < %v", i, pkt.Time, lastV)
			}
			lastV = pkt.Time
			nv++
			if pkt.IsKeyFrame {
				keys++
			}
			// Whole AVCC: 4-byte lengths covering the data, no
			// parameter sets or AUD.
			for b := pkt.Data; len(b) > 0; {
				if len(b) < 5 {
					t.Fatalf("video packet %d: trailing %d bytes", i, len(b))
				}
				n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
				if n == 0 || 4+n > len(b) {
					t.Fatalf("video packet %d: bad NAL length %d", i, n)
				}
				nalu := b[4 : 4+n]
				if video == av.H264 {
					if typ := nalu[0] & 0x1f; typ == 7 || typ == 8 || typ == 9 {
						t.Fatalf("video packet %d carries NAL type %d", i, typ)
					}
				} else if typ := (nalu[0] >> 1) & 0x3f; typ >= 32 && typ <= 35 {
					t.Fatalf("video packet %d carries NAL type %d", i, typ)
				}
				b = b[4+n:]
			}
		case 1:
			if !audio {
				t.Fatal("audio packet with audio disabled")
			}
			na++
		default:
			t.Fatalf("packet %d: Idx %d", i, pkt.Idx)
		}
	}
	// 50 frames, one key frame a second; the encoder may hold back the
	// last frames.
	if nv < 45 || nv > 50 || keys != 2 {
		t.Fatalf("%d video packets, %d key frames", nv, keys)
	}
	if audio && (na < 80 || na > 100) {
		t.Fatalf("%d audio packets, want about 94", na)
	}
	if lastV < 1700*time.Millisecond || lastV > 2*time.Second {
		t.Fatalf("last video time %v", lastV)
	}
}

func TestDialWithConn(t *testing.T) {
	for _, tc := range []struct {
		file  string
		video av.CodecType
		chunk int
	}{
		{"h264_aac.ts", av.H264, 7 * 188},
		{"h265_aac.ts", av.H265, 7 * 188},
		// Reads that split TS packets.
		{"h264_aac.ts", av.H264, 1000},
		{"h265_aac.ts", av.H265, 333},
	} {
		t.Run(tc.file, func(t *testing.T) {
			c, err := DialWithConn(SRTClientOptions{ReadWriteTimeout: 2 * time.Second}, newFakeConn(readFile(t, tc.file), tc.chunk, false))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.StreamID != "fake" {
				t.Fatalf("StreamID %q", c.StreamID)
			}
			pkts := drain(t, c)
			checkStream(t, c.CodecData, pkts, tc.video, true)
			if sig := <-c.Signals; sig != SignalStreamRTPStop {
				t.Fatalf("signal %d, want stop", sig)
			}
		})
	}
}

func TestDisableAudio(t *testing.T) {
	c, err := DialWithConn(SRTClientOptions{DisableAudio: true}, newFakeConn(readFile(t, "h264_aac.ts"), 1316, false))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	checkStream(t, c.CodecData, drain(t, c), av.H264, false)
}

// Garbage before the stream must be skipped.
func TestResync(t *testing.T) {
	data := append([]byte("\x47garbage\x00\x47\x01"), readFile(t, "h264_aac.ts")...)
	c, err := DialWithConn(SRTClientOptions{}, newFakeConn(data, 1316, false))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	checkStream(t, c.CodecData, drain(t, c), av.H264, true)
}

func TestNoStreams(t *testing.T) {
	_, err := DialWithConn(SRTClientOptions{ReadWriteTimeout: 300 * time.Millisecond}, newFakeConn(nil, 1, true))
	if !errors.Is(err, ErrNoStreams) {
		t.Fatalf("err %v, want ErrNoStreams", err)
	}
}

// The stream stops when no data arrives for ReadWriteTimeout.
func TestReadTimeout(t *testing.T) {
	start := time.Now()
	c, err := DialWithConn(SRTClientOptions{ReadWriteTimeout: 300 * time.Millisecond}, newFakeConn(readFile(t, "h264_aac.ts"), 1316, true))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for {
		if _, err = c.ReadPacket(); err != nil {
			break
		}
	}
	if !strings.Contains(err.Error(), "no data") {
		t.Fatalf("err %v, want the timeout", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stopped after %v", d)
	}
}

// muxH264 writes frames with the given parameter sets as MPEG-TS; the
// muxer repeats them in band before each key frame.
func muxH264(t *testing.T, w io.Writer, sps, pps []byte, start time.Duration, frames int) {
	t.Helper()
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	m := ts.NewMuxer(w)
	if err = m.WriteHeader([]av.CodecData{codec}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < frames; i++ {
		nalu := []byte{0x41, 0x9a, 0x02, 0x04, 0x11}
		if i%5 == 0 {
			nalu = []byte{0x65, 0x88, 0x84, 0x21, 0xa0, 0x33, 0x10}
		}
		data := append([]byte{0, 0, 0, byte(len(nalu))}, nalu...)
		pkt := av.Packet{IsKeyFrame: i%5 == 0, Data: data, Time: start + time.Duration(i)*40*time.Millisecond}
		if err = m.WritePacket(pkt); err != nil {
			t.Fatal(err)
		}
	}
}

var (
	codecSPS1 = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	codecPPS1 = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	codecSPS2 = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03, 0x00, 0x40, 0x00, 0x00, 0x0c, 0x83, 0xc6, 0x0c, 0xa8}
	codecPPS2 = []byte{0x68, 0xce, 0x0f, 0xc8}
)

// New in-band SPS/PPS raise SignalCodecUpdate and change Streams.
func TestCodecUpdate(t *testing.T) {
	sps1, pps1, sps2, pps2 := codecSPS1, codecPPS1, codecSPS2, codecPPS2
	var buf bytes.Buffer
	muxH264(t, &buf, sps1, pps1, 0, 10)
	muxH264(t, &buf, sps2, pps2, 400*time.Millisecond, 10)

	c, err := DialWithConn(SRTClientOptions{}, newFakeConn(buf.Bytes(), 1316, false))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	first := c.CodecData[0].(h264parser.CodecData)
	pkts := drain(t, c)
	if len(pkts) < 18 {
		t.Fatalf("%d packets", len(pkts))
	}
	if sig := <-c.Signals; sig != SignalCodecUpdate {
		t.Fatalf("signal %d, want codec update", sig)
	}
	codecs, _ := c.Streams()
	now := codecs[0].(h264parser.CodecData)
	if !bytes.Equal(first.SPS(), sps1) || !bytes.Equal(now.SPS(), sps2) || !bytes.Equal(now.PPS(), pps2) {
		t.Fatalf("codec data %x -> %x", first.SPS(), now.SPS())
	}
	if now.Width() == first.Width() {
		t.Fatalf("width stays %d", now.Width())
	}
}

func TestStampWrap(t *testing.T) {
	c := &SRTClient{}
	tr := &track{idx: 0}
	var got []time.Duration
	for _, raw := range []time.Duration{ptsWrap - 80*time.Millisecond, ptsWrap - 40*time.Millisecond, 0, 40 * time.Millisecond} {
		p := &av.Packet{Time: raw}
		c.stamp(tr, p)
		got = append(got, p.Time)
	}
	for i, want := range []time.Duration{0, 40, 80, 120} {
		// ptsWrap is not a whole number of milliseconds.
		if d := got[i] - want*time.Millisecond; d < -time.Millisecond || d > time.Millisecond {
			t.Fatalf("times %v", got)
		}
	}
}

func TestParseURL(t *testing.T) {
	config, addr, mode, err := parseURL(SRTClientOptions{
		URL:         "srt://127.0.0.1:9000?streamid=read:cam1&passphrase=0123456789&latency=250",
		DialTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:9000" || mode != ModeCaller || config.StreamId != "read:cam1" ||
		config.Passphrase != "0123456789" || config.Latency != 250*time.Millisecond || config.ConnectionTimeout != 2*time.Second {
		t.Fatalf("%s %s %+v", addr, mode, config)
	}
	if _, _, mode, _ = parseURL(SRTClientOptions{URL: "srt://:9000?mode=listener"}); mode != ModeListener {
		t.Fatalf("mode %q", mode)
	}
	for _, bad := range []string{"rtsp://127.0.0.1:9000", "srt://127.0.0.1", "srt://127.0.0.1:9000?passphrase=short"} {
		if _, _, _, err := parseURL(SRTClientOptions{URL: bad}); err == nil {
			t.Fatalf("%s: no error", bad)
		}
	}
	if _, err := Dial(SRTClientOptions{URL: "srt://127.0.0.1:9000?mode=rendezvous"}); err == nil {
		t.Fatal("rendezvous: no error")
	}
}

// After Close, ReadPacket drains the queue, then returns ErrClosed.
func TestClose(t *testing.T) {
	c, err := DialWithConn(SRTClientOptions{}, newFakeConn(readFile(t, "h264_aac.ts")[:20000], 1316, true))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	c.Close()
	for {
		if _, err = c.ReadPacket(); err != nil {
			break
		}
	}
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("err %v, want ErrClosed", err)
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"srt://host:9000?passphrase=secret123456&latency=200":      "srt://host:9000?passphrase=xxxxx&latency=200",
		"srt://host:9000?streamid=a&PassPhrase=secret123456":       "srt://host:9000?streamid=a&PassPhrase=xxxxx",
		"srt://user:pw123456@host:9000?token=abcdefgh&pbkeylen=16": "srt://user:xxxxx@host:9000?token=xxxxx&pbkeylen=16",
		"srt://host:9000?streamid=read:cam1":                       "srt://host:9000?streamid=read:cam1",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%s) = %s, want %s", in, got, want)
		}
	}
}

// No error of Dial carries the passphrase.
func TestDialErrorRedacted(t *testing.T) {
	const secret = "secret123456"
	for _, u := range []string{
		"srt://host?passphrase=" + secret,                           // no port (SplitHostPort)
		"rtsp://host:9000?passphrase=" + secret,                     // wrong scheme
		"srt://host:9000?passphrase=" + secret + "&x=%zz",           // bad escape
		"srt://host:9000 ?passphrase=" + secret,                     // unparsable
		"srt://host:9000?passphrase=" + secret + "&mode=rendezvous", // unsupported mode
		"srt://host:9000?passphrase=" + secret + "&pbkeylen=7",      // invalid config
		"srt://127.0.0.1:1?passphrase=" + secret + "&conntimeo=200", // nobody there
	} {
		_, err := Dial(SRTClientOptions{URL: u})
		if err == nil {
			t.Errorf("%s: no error", RedactURL(u))
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks the passphrase: %v", err)
		}
	}
}

// Cancelling the context ends a listener without DialTimeout and frees
// the port.
func TestDialContextListener(t *testing.T) {
	addr := fmt.Sprintf("127.0.0.1:%d", freeUDPPort(t))
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err := DialContext(ctx, SRTClientOptions{URL: "srt://" + addr + "?mode=listener"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("returned after %v", d)
	}
	ln, err := gosrt.Listen("srt", addr, gosrt.DefaultConfig())
	if err != nil {
		t.Fatalf("port still taken: %v", err)
	}
	ln.Close()
}

// A caller dial ends at the context deadline, before gosrt's handshake
// timeout.
func TestDialContextCaller(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := DialContext(ctx, SRTClientOptions{URL: fmt.Sprintf("srt://127.0.0.1:%d", freeUDPPort(t))})
	if err == nil {
		t.Fatal("no error")
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("returned after %v: %v", d, err)
	}
}

// The context also bounds the wait for codec data.
func TestDialContextProbe(t *testing.T) {
	ln, err := gosrt.Listen("srt", "127.0.0.1:0", gosrt.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		req, err := ln.Accept2()
		if err == nil {
			req.Accept() // and send nothing
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = DialContext(ctx, SRTClientOptions{URL: "srt://" + ln.Addr().String(), ReadWriteTimeout: 10 * time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("returned after %v", d)
	}
}

// SignalCodecUpdate never comes after a packet with the new parameter
// sets, for a reader that checks Signals before using a packet.
func TestCodecUpdateOrder(t *testing.T) {
	var first, second bytes.Buffer
	muxH264(t, &first, codecSPS1, codecPPS1, 0, 10)
	muxH264(t, &second, codecSPS2, codecPPS2, 400*time.Millisecond, 10)
	// Two reads: the first ends the probe; the second holds the last old
	// frame, the change and the new frames.
	conn := newFakeConn(nil, 1, false)
	conn.chunks = [][]byte{first.Bytes(), second.Bytes()}
	c, err := DialWithConn(SRTClientOptions{}, conn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var before, after int
	updated, stopped := false, false
	take := func(pkt *av.Packet) {
		// Two channels: a signal sent before this packet was queued is
		// waiting already; take it first.
		for pending := true; pending; {
			select {
			case sig := <-c.Signals:
				if sig == SignalCodecUpdate {
					updated = true
				} else {
					stopped = true
				}
			default:
				pending = false
			}
		}
		if !updated && pkt.Time >= 400*time.Millisecond {
			t.Fatalf("packet at %v before the codec update", pkt.Time)
		}
		if updated {
			after++
		} else {
			before++
		}
	}
	for !stopped {
		select {
		case sig := <-c.Signals:
			if sig == SignalCodecUpdate {
				updated = true
			} else {
				stopped = true
			}
		case pkt := <-c.OutgoingPacketQueue:
			take(pkt)
		}
	}
	for len(c.OutgoingPacketQueue) > 0 {
		take(<-c.OutgoingPacketQueue)
	}
	if !updated || before+after != 19 {
		t.Fatalf("updated %v, %d packets before, %d after", updated, before, after)
	}
}
