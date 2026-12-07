package relay

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	gosrt "github.com/datarhei/gosrt"

	"github.com/deepch/vdk/av"
)

// serveSRT serves the H.264+AAC test clip to every caller of a local gosrt
// listener, then closes the connection.
func serveSRT(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../format/srt/testdata/h264_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := gosrt.Listen("srt", "127.0.0.1:0", gosrt.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ln.Close)
	go func() {
		for {
			req, err := ln.Accept2()
			if err != nil {
				return
			}
			conn, err := req.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer conn.Close()
				for b := data; len(b) > 0; {
					n := min(7*188, len(b))
					if _, err := conn.Write(b[:n]); err != nil {
						return
					}
					b = b[n:]
					time.Sleep(time.Millisecond)
				}
				time.Sleep(500 * time.Millisecond)
			}()
		}
	}()
	return "srt://" + ln.Addr().String() + "?streamid=read:test"
}

// DialSRT is a Source: codecs, whole packets and SignalStop (relay's
// numbering) at the end of the stream.
func TestDialSRT(t *testing.T) {
	src, err := DialSRT(Config{URL: serveSRT(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	codecs := src.Codecs()
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
		t.Fatalf("codecs %v", codecs)
	}
	var packets int
	first := true
	timeout := time.After(10 * time.Second)
	for {
		select {
		case pkt := <-src.Packets():
			if first && (pkt.Idx != 0 || !pkt.IsKeyFrame) {
				t.Fatalf("first packet: idx %d key %v", pkt.Idx, pkt.IsKeyFrame)
			}
			first = false
			packets++
		case sig := <-src.Signals():
			if sig != SignalStop {
				t.Fatalf("signal %d, want SignalStop (%d)", sig, SignalStop)
			}
			if packets < 100 {
				t.Fatalf("%d packets before the stop", packets)
			}
			return
		case <-timeout:
			t.Fatal("no SignalStop")
		}
	}
}

// The default Dialer takes srt:// URLs.
func TestHubSRT(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := NewHub(ctx, Options{Logf: func(string, ...any) {}})
	if err := h.Add("srt", Config{URL: serveSRT(t), OnDemand: true}); err != nil {
		t.Fatal(err)
	}
	st, _ := h.Get("srt")
	cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
	defer ccancel()
	codecs, err := st.Codecs(cctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 2 || codecs[0].Type() != av.H264 {
		t.Fatalf("codecs %v", codecs)
	}
	v := st.Subscribe()
	defer v.Close()
	select {
	case pkt := <-v.Packets():
		if !pkt.IsKeyFrame {
			t.Fatal("first viewer packet is not a key frame")
		}
	case <-cctx.Done():
		t.Fatal("no packets")
	}
}

// SRT errors keep the passphrase out of the hub log.
func TestDialSRTRedacted(t *testing.T) {
	_, err := dialByScheme(Config{URL: "srt://host?passphrase=secret123456"})
	if err == nil || !strings.HasPrefix(err.Error(), "srt:") || strings.Contains(err.Error(), "secret123456") {
		t.Fatalf("err %v", err)
	}
}
