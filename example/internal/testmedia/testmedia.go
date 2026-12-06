// Package testmedia gives the example tests something to read: a two
// second clip (H.264 or H.265 video at 25 fps, AAC audio at 48 kHz), the
// same clip written to files, and fake RTSP and DVR-IP cameras that send
// it. It is used by tests only; the examples themselves do not import it.
package testmedia

import (
	"bytes"
	_ "embed"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format"
)

var (
	//go:embed testdata/test.h264
	rawH264 []byte
	//go:embed testdata/test.h265
	rawH265 []byte
	//go:embed testdata/test.aac
	rawAAC []byte
)

// FrameDuration is the video frame interval of the clip (25 fps).
const FrameDuration = 40 * time.Millisecond

func init() { format.RegisterAll() }

// RawH264 returns the Annex B H.264 elementary stream (one AUD per frame).
func RawH264() []byte { return bytes.Clone(rawH264) }

// RawH265 returns the Annex B H.265 elementary stream.
func RawH265() []byte { return bytes.Clone(rawH265) }

// RawAAC returns the ADTS AAC stream.
func RawAAC() []byte { return bytes.Clone(rawAAC) }

// Video returns the H.264 clip: 50 frames, a key frame every 10, with
// packet data in AVCC (4-byte length prefixes), as demuxers deliver it.
func Video(t testing.TB) (av.CodecData, []av.Packet) {
	t.Helper()
	cd, pkts, err := splitVideo(rawH264, false)
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

// VideoH265 returns the H.265 clip: 10 frames, the first a key frame.
func VideoH265(t testing.TB) (av.CodecData, []av.Packet) {
	t.Helper()
	cd, pkts, err := splitVideo(rawH265, true)
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

func splitVideo(raw []byte, hevc bool) (av.CodecData, []av.Packet, error) {
	var params [3][]byte
	var pkts []av.Packet
	var au []byte
	key := false
	flush := func() {
		if len(au) == 0 {
			return
		}
		pkts = append(pkts, av.Packet{
			IsKeyFrame: key,
			Data:       au,
			Time:       time.Duration(len(pkts)) * FrameDuration,
			Duration:   FrameDuration,
		})
		au, key = nil, false
	}
	add := func(n []byte) {
		au = append(au, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
		au = append(au, n...)
	}
	nalus, _ := h264parser.SplitNALUs(raw)
	for _, n := range nalus {
		if hevc {
			switch typ := (n[0] >> 1) & 0x3f; {
			case typ == h265parser.NAL_UNIT_ACCESS_UNIT_DELIMITER:
				flush()
			case typ >= 32 && typ <= 34:
				params[typ-32] = n
			case typ < 32:
				key = key || (typ >= 16 && typ <= 21)
				add(n)
			}
			continue
		}
		switch typ := n[0] & 0x1f; typ {
		case 9:
			flush()
		case 7:
			params[0] = n
		case 8:
			params[1] = n
		case 1, 5:
			key = key || typ == 5
			add(n)
		}
	}
	flush()
	if hevc {
		cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(params[0], params[1], params[2])
		return cd, pkts, err
	}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(params[0], params[1])
	return cd, pkts, err
}

// Audio returns the AAC clip as raw access units (no ADTS headers).
func Audio(t testing.TB) (av.CodecData, []av.Packet) {
	t.Helper()
	raw := rawAAC
	var cd aacparser.CodecData
	var pkts []av.Packet
	samples := 0
	for len(raw) > 0 {
		cfg, hdr, flen, n, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if cd.ConfigBytes == nil {
			if cd, err = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg); err != nil {
				t.Fatal(err)
			}
		}
		pkts = append(pkts, av.Packet{
			Data:     raw[hdr:flen],
			Time:     time.Duration(samples) * time.Second / time.Duration(cfg.SampleRate),
			Duration: time.Duration(n) * time.Second / time.Duration(cfg.SampleRate),
		})
		samples += n
		raw = raw[flen:]
	}
	return cd, pkts
}

// Clip returns H.264 (track 0) and AAC (track 1) interleaved by time.
func Clip(t testing.TB) ([]av.CodecData, []av.Packet) {
	t.Helper()
	vcd, video := Video(t)
	acd, audio := Audio(t)
	return []av.CodecData{vcd, acd}, Interleave(video, audio)
}

// Interleave merges a video (track 0) and an audio (track 1) packet list
// in time order.
func Interleave(video, audio []av.Packet) []av.Packet {
	var pkts []av.Packet
	for len(video) > 0 || len(audio) > 0 {
		if len(audio) > 0 && (len(video) == 0 || audio[0].Time < video[0].Time) {
			p := audio[0]
			p.Idx = 1
			pkts, audio = append(pkts, p), audio[1:]
		} else {
			p := video[0]
			p.Idx = 0
			pkts, video = append(pkts, p), video[1:]
		}
	}
	return pkts
}

// WriteFile writes the clip to dir/name; the extension picks the container
// (.mp4, .ts, .flv, .mkv). It returns the full path.
func WriteFile(t testing.TB, dir, name string) string {
	t.Helper()
	codecs, pkts := Clip(t)
	return Write(t, filepath.Join(dir, name), codecs, pkts)
}

// Write writes packets to path with the muxer avutil picks for its
// extension and returns path.
func Write(t testing.TB, path string, codecs []av.CodecData, pkts []av.Packet) string {
	t.Helper()
	m, err := avutil.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	for _, p := range pkts {
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// ReadFile opens path with avutil and returns its codecs and packets.
func ReadFile(t testing.TB, path string) ([]av.CodecData, []av.Packet) {
	t.Helper()
	d, err := avutil.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	var pkts []av.Packet
	for {
		p, err := d.ReadPacket()
		if err != nil {
			break
		}
		pkts = append(pkts, p)
	}
	return codecs, pkts
}

// Count returns how many packets of each kind pkts has.
func Count(codecs []av.CodecData, pkts []av.Packet) (video, audio, keys int) {
	for _, p := range pkts {
		if int(p.Idx) >= len(codecs) {
			continue
		}
		if codecs[p.Idx].Type().IsVideo() {
			video++
			if p.IsKeyFrame {
				keys++
			}
		} else {
			audio++
		}
	}
	return
}

// Exists fails the test unless path is a non-empty file.
func Exists(t testing.TB, path string) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() == 0 {
		t.Fatalf("%s is empty", path)
	}
}

// WaitTCP waits until something listens on addr.
func WaitTCP(t testing.TB, addr string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("nothing listens on %s", addr)
}

// FreeAddr returns a free 127.0.0.1 TCP address, for servers that cannot
// take a listener.
func FreeAddr(t testing.TB) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}
