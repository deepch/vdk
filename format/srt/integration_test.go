package srt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	gosrt "github.com/datarhei/gosrt"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
)

// Integration tests: a real SRT session over UDP loopback, with gosrt on
// the other side.

const testPassphrase = "vdk-srt-secret"

// sendTS writes data as a live sender does: 7 TS packets per SRT packet.
func sendTS(conn gosrt.Conn, data []byte) error {
	for i := 0; len(data) > 0; i++ {
		n := min(7*188, len(data))
		if _, err := conn.Write(data[:n]); err != nil {
			return err
		}
		data = data[n:]
		if i%20 == 19 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	return nil
}

// readAll reads packets until SignalStreamRTPStop, rtspv2 style.
func readAll(t *testing.T, c *SRTClient) []av.Packet {
	t.Helper()
	var pkts []av.Packet
	deadline := time.After(10 * time.Second)
	for {
		select {
		case pkt := <-c.OutgoingPacketQueue:
			pkts = append(pkts, *pkt)
		case sig := <-c.Signals:
			if sig == SignalStreamRTPStop {
				for {
					select {
					case pkt := <-c.OutgoingPacketQueue:
						pkts = append(pkts, *pkt)
					default:
						return pkts
					}
				}
			}
		case <-deadline:
			t.Fatal("no stop signal")
		}
	}
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

// TestCallerIntegration: the client dials a gosrt listener that serves
// the clip to the stream id read:cam1, encrypted.
func TestCallerIntegration(t *testing.T) {
	for _, file := range []string{"h264_aac.ts", "h265_aac.ts"} {
		t.Run(file, func(t *testing.T) {
			data := readFile(t, file)
			config := gosrt.DefaultConfig()
			ln, err := gosrt.Listen("srt", "127.0.0.1:0", config)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			served := make(chan error, 1)
			go func() {
				req, err := ln.Accept2()
				if err != nil {
					served <- err
					return
				}
				if req.StreamId() != "read:cam1" || !req.IsEncrypted() {
					req.Reject(gosrt.REJ_BADSECRET)
					served <- fmt.Errorf("stream id %q, encrypted %v", req.StreamId(), req.IsEncrypted())
					return
				}
				if err = req.SetPassphrase(testPassphrase); err != nil {
					served <- err
					return
				}
				conn, err := req.Accept()
				if err != nil {
					served <- err
					return
				}
				err = sendTS(conn, data)
				// Let the receiver drain its buffer before the shutdown.
				time.Sleep(time.Second)
				conn.Close()
				served <- err
			}()

			url := fmt.Sprintf("srt://%s?streamid=read:cam1&passphrase=%s&latency=120", ln.Addr(), testPassphrase)
			c, err := Dial(SRTClientOptions{URL: url, DialTimeout: 3 * time.Second, ReadWriteTimeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.StreamID != "read:cam1" {
				t.Fatalf("StreamID %q", c.StreamID)
			}
			video := av.H264
			if file == "h265_aac.ts" {
				video = av.H265
			}
			checkStream(t, c.CodecData, readAll(t, c), video, true)
			if err = <-served; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestCallerWrongPassphrase: the handshake fails, Dial returns an error.
func TestCallerWrongPassphrase(t *testing.T) {
	ln, err := gosrt.Listen("srt", "127.0.0.1:0", gosrt.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			req, err := ln.Accept2()
			if err != nil {
				return
			}
			if req.SetPassphrase(testPassphrase) != nil {
				req.Reject(gosrt.REJ_BADSECRET)
				continue
			}
			if conn, err := req.Accept(); err == nil {
				conn.Close()
			}
		}
	}()
	url := fmt.Sprintf("srt://%s?passphrase=wrong-passphrase", ln.Addr())
	if c, err := Dial(SRTClientOptions{URL: url, DialTimeout: 2 * time.Second, ReadWriteTimeout: time.Second}); err == nil {
		c.Close()
		t.Fatal("no error")
	}
}

// TestListenerIntegration: the client listens and a gosrt caller
// publishes to it, as ffmpeg or OBS would. A caller with a wrong stream id
// is rejected first.
func TestListenerIntegration(t *testing.T) {
	data := readFile(t, "h264_aac.ts")
	addr := fmt.Sprintf("127.0.0.1:%d", freeUDPPort(t))

	type result struct {
		c   *SRTClient
		err error
	}
	done := make(chan result, 1)
	go func() {
		url := fmt.Sprintf("srt://%s?mode=listener&streamid=publish:cam1&passphrase=%s", addr, testPassphrase)
		c, err := Dial(SRTClientOptions{URL: url, DialTimeout: 5 * time.Second, ReadWriteTimeout: 5 * time.Second})
		done <- result{c, err}
	}()

	dial := func(streamID string) (gosrt.Conn, error) {
		config := gosrt.DefaultConfig()
		config.StreamId = streamID
		config.Passphrase = testPassphrase
		var conn gosrt.Conn
		var err error
		// The listener may not be up yet.
		for i := 0; i < 20; i++ {
			if conn, err = gosrt.Dial("srt", addr, config); err == nil {
				return conn, nil
			}
			time.Sleep(100 * time.Millisecond)
			if streamID != "publish:cam1" {
				break
			}
		}
		return nil, err
	}
	time.Sleep(200 * time.Millisecond)
	if conn, err := dial("publish:other"); err == nil {
		conn.Close()
		t.Fatal("caller with another stream id accepted")
	}
	pub, err := dial("publish:cam1")
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		err := sendTS(pub, data)
		time.Sleep(time.Second)
		pub.Close()
		sent <- err
	}()

	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.c.Close()
	if r.c.StreamID != "publish:cam1" {
		t.Fatalf("StreamID %q", r.c.StreamID)
	}
	checkStream(t, r.c.CodecData, readAll(t, r.c), av.H264, true)
	if err = <-sent; err != nil {
		t.Fatal(err)
	}
}

// TestListenerTimeout: no caller within DialTimeout.
func TestListenerTimeout(t *testing.T) {
	url := fmt.Sprintf("srt://127.0.0.1:%d?mode=listener", freeUDPPort(t))
	start := time.Now()
	if c, err := Dial(SRTClientOptions{URL: url, DialTimeout: 300 * time.Millisecond}); err == nil {
		c.Close()
		t.Fatal("no error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("returned after %v", d)
	}
}

// TestAvutilOpen: avutil.Open reads srt:// through Handler.
func TestAvutilOpen(t *testing.T) {
	data := readFile(t, "h264_aac.ts")
	ln, err := gosrt.Listen("srt", "127.0.0.1:0", gosrt.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		req, err := ln.Accept2()
		if err != nil {
			return
		}
		conn, err := req.Accept()
		if err != nil {
			return
		}
		sendTS(conn, data)
		time.Sleep(time.Second)
		conn.Close()
	}()

	handlers := avutil.Handlers{}
	handlers.Add(Handler)
	demuxer, err := handlers.Open(fmt.Sprintf("srt://%s", ln.Addr()))
	if err != nil {
		t.Fatal(err)
	}
	defer demuxer.Close()
	codecs, err := demuxer.Streams()
	if err != nil || len(codecs) != 2 {
		t.Fatalf("streams %v %v", codecs, err)
	}
	pkt, err := demuxer.ReadPacket()
	if err != nil || pkt.Idx != 0 || !pkt.IsKeyFrame {
		t.Fatalf("first packet %+v %v", pkt.Idx, err)
	}
}

// TestListenerRejectCodes: a wrong stream id is "not found", a missing or
// wrong passphrase a secret problem.
func TestListenerRejectCodes(t *testing.T) {
	addr := fmt.Sprintf("127.0.0.1:%d", freeUDPPort(t))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		url := fmt.Sprintf("srt://%s?mode=listener&streamid=publish:cam1&passphrase=%s", addr, testPassphrase)
		_, err := DialContext(ctx, SRTClientOptions{URL: url})
		done <- err
	}()
	// gosrt reports a rejection as "REJECT (<code in base 32>)".
	code := func(r gosrt.RejectionReason) string {
		return "REJECT (" + strconv.FormatUint(uint64(r), 32) + ")"
	}
	for _, tc := range []struct {
		streamID, passphrase string
		want                 gosrt.RejectionReason
	}{
		{"publish:other", testPassphrase, gosrt.REJX_NOTFOUND},
		{"publish:cam1", "", gosrt.REJ_UNSECURE},
		{"publish:cam1", "wrong-passphrase", gosrt.REJ_BADSECRET},
	} {
		config := gosrt.DefaultConfig()
		config.StreamId = tc.streamID
		config.Passphrase = tc.passphrase
		var err error
		for i := 0; i < 20; i++ { // the listener may not be up yet
			var conn gosrt.Conn
			if conn, err = gosrt.Dial("srt", addr, config); err == nil {
				conn.Close()
				t.Fatalf("%+v accepted", tc)
			}
			if strings.Contains(err.Error(), "REJECT") {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !strings.Contains(err.Error(), code(tc.want)) {
			t.Errorf("%s/%q: %v, want %s", tc.streamID, tc.passphrase, err, code(tc.want))
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("listener: %v", err)
	}
}
