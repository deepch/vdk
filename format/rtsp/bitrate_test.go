package rtsp

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bitrateStep is one moment in a window. add and query at the same
// time add first. No time has passed yet, so the rate is 0. A later
// instant in that first second uses a one-second divisor.
type bitrateStep struct {
	at    time.Duration
	add   int
	query bool
	want  int64
}

func TestBitrate(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	tests := []struct {
		name      string
		nilWindow bool
		steps     []bitrateStep
	}{
		{
			name:      "no bytes",
			nilWindow: false,
			steps: []bitrateStep{
				{at: 5 * time.Second, query: true, want: 0},
			},
		},
		{
			name:      "nil window and zero client",
			nilWindow: true,
		},
		{
			// The query is the same instant as the first byte, so no
			// time has passed and the rate is 0. One millisecond later
			// the divisor is one second.
			name: "no time elapsed since the first byte",
			steps: []bitrateStep{
				{at: 0, add: 1000, query: true, want: 0},
			},
		},
		{
			// 100 * 8 / 3 = 266
			name: "partial window divides by elapsed",
			steps: []bitrateStep{
				{at: 0, add: 100},
				{at: 3 * time.Second, query: true, want: 266},
			},
		},
		{
			// At 60s the first byte has age 60 and is outside. The byte
			// from 1s remains: 7500 * 8 / 60 = 1000.
			name: "full window divides by 60",
			steps: []bitrateStep{
				{at: 0, add: 7500},
				{at: time.Second, add: 7500},
				{at: 60 * time.Second, query: true, want: 1000},
			},
		},
		{
			// At 70s the byte from 0s is gone. The byte from 40s remains.
			// 7500 * 8 / 60 = 1000
			name: "past 60 seconds divides bytes still inside by 60",
			steps: []bitrateStep{
				{at: 0, add: 7500},
				{at: 40 * time.Second, add: 7500},
				{at: 70 * time.Second, query: true, want: 1000},
			},
		},
		{
			// Age 60 is outside. At 60s only the byte from 10s remains:
			// 5000 * 8 / 60 = 666. At 61s it is still inside.
			name: "byte older than 60 seconds drops",
			steps: []bitrateStep{
				{at: 0, add: 5000},
				{at: 10 * time.Second, add: 5000},
				{at: 60 * time.Second, query: true, want: 666},
				{at: 61 * time.Second, query: true, want: 666},
			},
		},
		{
			// A pure query at 60s has already dropped the byte from 0s
			// (age 60): 5000 * 8 / 60 = 666. Writing into that same slot
			// must keep the byte from 30s and must not bring 0s back:
			// 6000 * 8 / 60 = 800.
			name: "write at 60 seconds keeps only ages 0 through 59",
			steps: []bitrateStep{
				{at: 0, add: 5000},
				{at: 30 * time.Second, add: 5000},
				{at: 60 * time.Second, query: true, want: 666},
				{at: 60 * time.Second, add: 1000, query: true, want: 800},
			},
		},
		{
			// After the gap the new byte is a new window: 5000 * 8 / 5 = 8000.
			// Dividing the same byte by 60 would be 666.
			name: "pause that clears the window starts it over",
			steps: []bitrateStep{
				{at: 0, add: 5000},
				{at: 61 * time.Second, query: true, want: 0},
				{at: 61 * time.Second, add: 5000},
				{at: 66 * time.Second, query: true, want: 8000},
			},
		},
		{
			// At 59s both bytes are inside and the divisor is 59s:
			// 18000 * 8 / 59 = 2440. At 60s the first byte is outside:
			// 9000 * 8 / 60 = 1200. At 80s the later byte remains.
			name: "silence in a full window lowers the average",
			steps: []bitrateStep{
				{at: 0, add: 9000},
				{at: 30 * time.Second, add: 9000},
				{at: 59 * time.Second, query: true, want: 2440},
				{at: 60 * time.Second, query: true, want: 1200},
				{at: 80 * time.Second, query: true, want: 1200},
			},
		},
		{
			// 2e9 * 8 * 1000 / 1000 = 16000000000. The product fits in
			// int64. sum*8*1000 overflows only around 1e15 bytes.
			name: "two billion bytes stays in int64",
			steps: []bitrateStep{
				{at: 0, add: 2_000_000_000},
				{at: time.Second, query: true, want: 16_000_000_000},
			},
		},
		{
			// 1000 * 8 * 1000 / 1500 = 5333. Dividing the same bytes by
			// the nanosecond count would be 5331.
			name: "rate divides by elapsed milliseconds",
			steps: []bitrateStep{
				{at: 0, add: 1000},
				{at: 1500*time.Millisecond + 500*time.Microsecond, query: true, want: 5333},
			},
		},
		{
			// The second sample is before the window start. It is
			// ignored, and the first sample stays. Elapsed is 100ms,
			// so the divisor is one second: 5000 * 8 / 1 = 40000.
			name: "sample before the window start is ignored",
			steps: []bitrateStep{
				{at: time.Second + 500*time.Millisecond, add: 5000},
				{at: time.Second + 100*time.Millisecond, add: 100},
				{at: time.Second + 600*time.Millisecond, query: true, want: 40000},
			},
		},
		{
			// An add at 5s is before the newest byte but does not
			// discard it. At 10s all three seconds are inside:
			// 3000 * 8 / 10 = 2400.
			name: "add before the newest second keeps later bytes",
			steps: []bitrateStep{
				{at: 0, add: 1000},
				{at: 10 * time.Second, add: 1000},
				{at: 5 * time.Second, add: 1000},
				{at: 10 * time.Second, query: true, want: 2400},
			},
		},
		{
			// Bitrate may sample S+0.999 before the packet reader
			// records S+1. That query must not clear the window, and
			// the following query returns the same rate:
			// 2000 * 8 / 1 = 16000.
			name: "query before the newest second keeps the window",
			steps: []bitrateStep{
				{at: 0, add: 1000},
				{at: time.Second, add: 1000},
				{at: 999 * time.Millisecond, query: true, want: 16000},
				{at: time.Second, query: true, want: 16000},
			},
		},
		{
			// A reader sampled 29.999s while the writer recorded second
			// 30. The query must not return 0 or clear the window.
			// 6000 * 8 / 30 = 1600.
			name: "query at 29.999s after second 30 keeps the window",
			steps: []bitrateStep{
				{at: 0, add: 3000},
				{at: 30 * time.Second, add: 3000},
				{at: 29*time.Second + 999*time.Millisecond, query: true, want: 1600},
				{at: 30 * time.Second, query: true, want: 1600},
			},
		},
		{
			// 125000 bytes read 1ms later is 1e9 bit/s if the divisor is
			// that millisecond. The divisor is at least one second:
			// 125000 * 8 / 1 = 1000000.
			name: "divisor is at least one second",
			steps: []bitrateStep{
				{at: 0, add: 125_000},
				{at: time.Millisecond, query: true, want: 1_000_000},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.nilWindow {
				var w *bitrateWindow
				w.add(5, base)
				if got := w.bitrate(base); got != 0 {
					t.Fatalf("nil window bitrate = %d, want 0", got)
				}
				var c Client
				if got := c.Bitrate(); got != 0 {
					t.Fatalf("zero Client bitrate = %d, want 0", got)
				}
				return
			}
			w := newBitrateWindow()
			for _, st := range tt.steps {
				at := base.Add(st.at)
				if st.add > 0 {
					w.add(st.add, at)
				}
				if !st.query {
					continue
				}
				if got := w.bitrate(at); got != st.want {
					t.Fatalf("at %s: bitrate = %d, want %d", st.at, got, st.want)
				}
			}
		})
	}
}

func TestBitrateRTP(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{name: "two tracks sum into one rate", fn: testBitrateTwoTracks},
		{name: "tcp and udp count payload without header or padding", fn: testBitrateTCPAndUDP},
		{name: "codec error still counts payload", fn: testBitrateCodecErrorCounts},
		{name: "short packet and codec change are not counted", fn: testBitrateSkipsEarlyExits},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.fn(t)
		})
	}
}

// bitrateSinceFirst asks the window d after its first counted byte.
func bitrateSinceFirst(c *Client, d time.Duration) int64 {
	c.bitrate.mu.Lock()
	start := c.bitrate.start
	c.bitrate.mu.Unlock()
	return c.bitrate.bitrate(start.Add(d))
}

func testBitrateTwoTracks(t *testing.T) {
	t.Helper()
	c := testClient()
	c.bitrate = newBitrateWindow()
	// Video payload is 6 bytes; the access unit is 4 + 6. Audio payload
	// is 10 bytes. The rate is (6+10)*8/2 = 64, not the access-unit sizes.
	pkts := feed(t, c,
		block(0, h264PT, true, 1, 0, idrSlice1),
		block(1, pcmaPT, true, 1, 0, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}),
	)
	if len(pkts) != 2 || len(pkts[0].Data) != 10 || len(pkts[1].Data) != 10 {
		t.Fatalf("packets = %d, lens %d %d", len(pkts), len(pkts[0].Data), len(pkts[1].Data))
	}
	if got := bitrateSinceFirst(c, 2*time.Second); got != 64 {
		t.Fatalf("bitrate = %d, want 64", got)
	}
}

// paddedPCMA is one RTP datagram: 12-byte header, one CSRC, a one-word
// extension, 5 payload bytes, and 4 padding bytes. The payload length
// after the header, CSRC, extension, and padding are removed is 5.
func paddedPCMA() []byte {
	p := []byte{
		0xB1, pcmaPT, 0x00, 0x01, // V=2 P X CC=1
		0x00, 0x00, 0x00, 0x10, // timestamp
		0x00, 0x00, 0x00, 0x42, // SSRC
		0x11, 0x22, 0x33, 0x44, // CSRC
		0x00, 0x00, 0x00, 0x01, // extension profile, length 1
		0xAA, 0xBB, 0xCC, 0xDD, // extension
		9, 8, 7, 6, 5, // payload
		0, 0, 0, 4, // padding, last byte is its length
	}
	return p
}

func testBitrateTCPAndUDP(t *testing.T) {
	t.Helper()
	c := testClient()
	c.bitrate = newBitrateWindow()
	rtp := paddedPCMA()
	interleaved := []byte{'$', 2, byte(len(rtp) >> 8), byte(len(rtp))}
	interleaved = append(interleaved, rtp...)
	if _, _, err := c.handleBlock(interleaved); err != nil {
		t.Fatal(err)
	}
	// Odd channel is RTCP and must not move the window.
	rtcp := []byte{'$', 3, 0, 8, 0x80, 201, 0, 1, 0, 0, 0, 0}
	if _, _, err := c.handleBlock(rtcp); err != nil {
		t.Fatal(err)
	}
	if got := bitrateSinceFirst(c, time.Second); got != 40 {
		t.Fatalf("after tcp: bitrate = %d, want 40", got)
	}

	c.udp = newUDPTransport(net.IPv4(192, 0, 2, 1))
	c.RtspTimeout = time.Second
	// Rejected before handleRtpPacket: version is not 2.
	c.udp.packets <- udpPacket{stream: 1, data: make([]byte, 20)}
	c.udp.packets <- udpPacket{stream: 1, data: append([]byte(nil), rtp...)}
	if _, err := c.readPacket(); err != nil {
		t.Fatal(err)
	}
	// 5 + 5 bytes over 1s from the first byte = 80. Header and padding stay out.
	if got := bitrateSinceFirst(c, time.Second); got != 80 {
		t.Fatalf("after udp: bitrate = %d, want 80", got)
	}
}

func testBitrateCodecErrorCounts(t *testing.T) {
	t.Helper()
	c := testClient()
	c.bitrate = newBitrateWindow()
	// One-byte H.264 payload: the length is known, then the NAL parse fails.
	rtp := []byte{0x80, h264PT, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0x65}
	block := []byte{'$', 0, 0, byte(len(rtp))}
	block = append(block, rtp...)
	if _, _, err := c.handleBlock(block); err == nil {
		t.Fatal("short h264 payload returned no error")
	}
	if got := bitrateSinceFirst(c, time.Second); got != 8 {
		t.Fatalf("bitrate = %d, want 8", got)
	}
}

func testBitrateSkipsEarlyExits(t *testing.T) {
	t.Helper()
	c := testClient()
	c.bitrate = newBitrateWindow()
	short := []byte{'$', 0, 0, 4, 0x80, h264PT, 0, 1}
	if _, _, err := c.handleBlock(short); err == nil {
		t.Fatal("short rtp returned no error")
	}
	c.streams[0].spsChanged = true
	c.streams[0].ppsChanged = true
	_, _, err := c.handleBlock(block(0, h264PT, true, 1, 0, idrSlice1))
	if err != ErrCodecDataChange {
		t.Fatalf("codec change: %v", err)
	}
	if c.bitrate.open {
		t.Fatal("early exits counted payload")
	}
}

func TestBitrateDialWindow(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				io.Copy(io.Discard, conn)
				conn.Close()
			}()
		}
	}()
	url := "rtsp://" + ln.Addr().String() + "/cam"
	c1, err := DialTimeout(url, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c1.Close() })
	c2, err := DialTimeout(url, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2.Close() })
	if c1.bitrate == nil || c2.bitrate == nil || c1.bitrate == c2.bitrate {
		t.Fatal("Dial did not give each client its own window")
	}
	at := time.Unix(1_700_000_000, 0)
	c1.bitrate.add(1000, at)
	nc, err := c1.HandleCodecDataChange()
	if err != nil {
		t.Fatal(err)
	}
	if nc.bitrate != c1.bitrate {
		t.Fatal("HandleCodecDataChange dropped the window")
	}
	if got := c1.bitrate.bitrate(at.Add(time.Second)); got != 8000 {
		t.Fatalf("old client bitrate = %d, want 8000", got)
	}
	if got := nc.bitrate.bitrate(at.Add(time.Second)); got != 8000 {
		t.Fatalf("codec-change client bitrate = %d, want 8000", got)
	}
	if got := c2.bitrate.bitrate(at.Add(time.Second)); got != 0 {
		t.Fatalf("new dial bitrate = %d, want 0", got)
	}
}

// One writer and four readers share the real clock. A query must not
// clear the window, so a reader that has already seen a positive rate
// does not later see 0.
func TestBitrateOneWriterFourReaders(t *testing.T) {
	c := testClient()
	c.bitrate = newBitrateWindow()
	c.countPayload(1000)
	time.Sleep(2 * time.Millisecond)
	if got := c.Bitrate(); got == 0 {
		t.Fatal("preload bitrate is 0")
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	var wg sync.WaitGroup
	var cleared atomic.Int64
	wg.Add(5)
	go func() {
		defer wg.Done()
		payload := []byte{1, 2, 3, 4, 5, 6, 7, 8}
		var seq uint16 = 1
		for time.Now().Before(deadline) {
			c.handleBlock(block(1, pcmaPT, true, seq, uint32(seq)*160, payload))
			seq++
		}
	}()
	for i := 0; i < 4; i++ {
		go func() {
			defer wg.Done()
			var seen bool
			for time.Now().Before(deadline) {
				got := c.Bitrate()
				if got > 0 {
					seen = true
					continue
				}
				if seen {
					cleared.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if n := cleared.Load(); n != 0 {
		t.Fatalf("a reader saw 0 after a positive rate, %d times", n)
	}
	if got := c.Bitrate(); got == 0 {
		t.Fatal("bitrate is 0 after the writer ran")
	}
}

func TestBitrateConcurrentWithPackets(t *testing.T) {
	c := testClient()
	c.bitrate = newBitrateWindow()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		payload := []byte{1, 2, 3, 4}
		for i := 0; i < 200; i++ {
			c.handleBlock(block(1, pcmaPT, true, uint16(i), uint32(i*160), payload))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = c.Bitrate()
		}
	}()
	wg.Wait()
}
