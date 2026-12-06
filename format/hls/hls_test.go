package hls

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

// clip is testdata/test.h264 (2 s, 25 fps, key frame every 10 frames)
// and testdata/test.aac (2 s), interleaved by time.
func clip(t *testing.T) ([]av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("testdata/test.h264")
	if err != nil {
		t.Fatal(err)
	}
	var sps, pps []byte
	var video []av.Packet
	var au [][]byte
	key := false
	flush := func() {
		if len(au) == 0 {
			return
		}
		var b []byte
		for _, n := range au {
			b = append(append(b, 0, 0, 0, 1), n...)
		}
		video = append(video, av.Packet{IsKeyFrame: key, Data: b, Time: time.Duration(len(video)) * 40 * time.Millisecond})
		au, key = nil, false
	}
	nalus, _ := h264parser.SplitNALUs(raw)
	for _, n := range nalus {
		switch typ := n[0] & 0x1f; typ {
		case 9:
			flush()
		case 7:
			sps = n
		case 8:
			pps = n
		case 1, 5:
			key = key || typ == 5
			au = append(au, n)
		}
	}
	flush()
	vcd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}

	raw, err = os.ReadFile("testdata/test.aac")
	if err != nil {
		t.Fatal(err)
	}
	var acd aacparser.CodecData
	var audio []av.Packet
	samples := 0
	for len(raw) > 0 {
		cfg, hdr, flen, n, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if acd.ConfigBytes == nil {
			acd, _ = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg)
		}
		audio = append(audio, av.Packet{Idx: 1, Data: raw[hdr:flen], Time: time.Duration(samples) * time.Second / 48000})
		samples += n
		raw = raw[flen:]
	}

	var pkts []av.Packet
	for len(video) > 0 || len(audio) > 0 {
		if len(audio) > 0 && (len(video) == 0 || audio[0].Time < video[0].Time) {
			pkts, audio = append(pkts, audio[0]), audio[1:]
		} else {
			pkts, video = append(pkts, video[0]), video[1:]
		}
	}
	return []av.CodecData{vcd, acd}, pkts
}

func get(t *testing.T, h http.Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}

var (
	extinf = regexp.MustCompile(`#EXTINF:([0-9.]+),`)
	partRe = regexp.MustCompile(`#EXT-X-PART:DURATION=([0-9.]+)(,INDEPENDENT=YES)?,URI="([^"]+)"`)
)

// probe concatenates init and media and checks that ffmpeg decodes them.
func probe(t *testing.T, media []byte, want ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	name := filepath.Join(t.TempDir(), "out.mp4")
	os.WriteFile(name, media, 0o644)
	out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-show_entries", "stream=codec_name,nb_read_frames", "-of", "csv=p=0", name).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, out)
	}
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			t.Errorf("ffprobe: no %q in\n%s", w, out)
		}
	}
	dec, err := exec.Command("ffmpeg", "-v", "error", "-i", name, "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(dec)) > 0 {
		t.Fatalf("decode: %v\n%s", err, dec)
	}
}

func TestPlainHLS(t *testing.T) {
	codecs, pkts := clip(t)
	m, err := NewMuxer(codecs, Options{SegmentDuration: 400 * time.Millisecond, Segments: 10})
	if err != nil {
		t.Fatal(err)
	}
	if c := m.Codecs(); !strings.HasPrefix(c, "avc1.") || !strings.HasSuffix(c, ",mp4a.40.2") {
		t.Errorf("Codecs() = %q", c)
	}
	for _, p := range pkts {
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	code, pl := get(t, m, "/index.m3u8")
	if code != 200 {
		t.Fatalf("playlist: %d %s", code, pl)
	}
	for _, want := range []string{"#EXT-X-VERSION:7", "#EXT-X-TARGETDURATION:1", "#EXT-X-MEDIA-SEQUENCE:0", `#EXT-X-MAP:URI="init.mp4"`, "seg/0.m4s"} {
		if !strings.Contains(pl, want) {
			t.Errorf("playlist has no %q:\n%s", want, pl)
		}
	}
	if strings.Contains(pl, "#EXT-X-PART") {
		t.Errorf("plain HLS with parts:\n%s", pl)
	}
	// 50 frames, a key frame every 10: four complete segments of 0.4 s,
	// the fifth is still open
	durs := extinf.FindAllStringSubmatch(pl, -1)
	if len(durs) != 4 {
		t.Fatalf("%d segments:\n%s", len(durs), pl)
	}
	for _, d := range durs {
		if d[1] != "0.40000" {
			t.Errorf("segment duration %s", d[1])
		}
	}

	media := append([]byte(nil), m.Init()...)
	for i := 0; i < 4; i++ {
		code, seg := get(t, m, "/seg/"+strconv.Itoa(i)+".m4s")
		if code != 200 {
			t.Fatalf("seg %d: %d", i, code)
		}
		media = append(media, seg...)
	}
	probe(t, media, "h264,40", "aac,")
}

func TestLowLatency(t *testing.T) {
	codecs, pkts := clip(t)
	m, err := NewMuxer(codecs, Options{SegmentDuration: 400 * time.Millisecond, PartDuration: 130 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkts {
		m.WritePacket(p)
	}
	_, pl := get(t, m, "/index.m3u8")
	for _, want := range []string{"#EXT-X-VERSION:9", "CAN-BLOCK-RELOAD=YES", "#EXT-X-PART-INF:PART-TARGET=0.13000", "#EXT-X-PRELOAD-HINT:TYPE=PART"} {
		if !strings.Contains(pl, want) {
			t.Errorf("playlist has no %q:\n%s", want, pl)
		}
	}
	// 3 complete segments in the window plus the open one
	if n := len(extinf.FindAllString(pl, -1)); n != 3 {
		t.Errorf("%d segments in the window:\n%s", n, pl)
	}
	parts := partRe.FindAllStringSubmatch(pl, -1)
	if len(parts) == 0 {
		t.Fatalf("no parts:\n%s", pl)
	}
	for _, p := range parts {
		d, _ := strconv.ParseFloat(p[1], 64)
		if d > 0.13 || d <= 0 {
			t.Errorf("part %s: duration %s > target", p[3], p[1])
		}
		if strings.HasSuffix(p[3], ".0.m4s") != (p[2] != "") {
			t.Errorf("part %s: INDEPENDENT=%q", p[3], p[2])
		}
		if code, _ := get(t, m, "/"+p[3]); code != 200 {
			t.Errorf("part %s: %d", p[3], code)
		}
	}

	// the parts of a segment add up to the segment
	_, seg := get(t, m, "/seg/2.m4s")
	var joined []byte
	for i := 0; ; i++ {
		code, b := get(t, m, "/part/2."+strconv.Itoa(i)+".m4s")
		if code != 200 {
			break
		}
		joined = append(joined, b...)
	}
	if seg != string(joined) || len(seg) == 0 {
		t.Errorf("segment 2: %d bytes, its parts %d", len(seg), len(joined))
	}
}

func TestBlockingReload(t *testing.T) {
	codecs, pkts := clip(t)
	m, _ := NewMuxer(codecs, Options{SegmentDuration: 400 * time.Millisecond, PartDuration: 130 * time.Millisecond})
	srv := httptest.NewServer(m)
	defer srv.Close()

	// before any packet: the playlist waits for the first part
	type result struct {
		code int
		body string
		at   time.Time
	}
	fetch := func(path string) chan result {
		ch := make(chan result, 1)
		go func() {
			res, err := http.Get(srv.URL + path)
			if err != nil {
				ch <- result{code: -1, body: err.Error()}
				return
			}
			b, _ := io.ReadAll(res.Body)
			ch <- result{res.StatusCode, string(b), time.Now()}
		}()
		return ch
	}
	first := fetch("/index.m3u8")
	block := fetch("/index.m3u8?_HLS_msn=2&_HLS_part=1")
	hint := fetch("/part/1.0.m4s")
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	for _, p := range pkts {
		m.WritePacket(p)
	}
	// Usually answered with part 0.0; on a slow machine the request may
	// arrive after all packets, when the window has moved on.
	r := <-first
	if r.code != 200 || !strings.Contains(r.body, "#EXT-X-PART:") {
		t.Errorf("first playlist: %d\n%s", r.code, r.body)
	}
	r = <-block
	if r.code != 200 || !strings.Contains(r.body, `URI="part/2.1.m4s"`) || r.at.Before(start) {
		t.Errorf("blocking playlist: %d\n%s", r.code, r.body)
	}
	r = <-hint
	if r.code != 200 || len(r.body) == 0 {
		t.Errorf("preloaded part: %d", r.code)
	}

	if code, _ := get(t, m, "/index.m3u8?_HLS_msn=99"); code != http.StatusBadRequest {
		t.Errorf("far future msn: %d", code)
	}
	if code, _ := get(t, m, "/part/0.99.m4s"); code != http.StatusNotFound {
		t.Errorf("missing part: %d", code)
	}
	if code, _ := get(t, m, "/seg/x.m4s"); code != http.StatusNotFound {
		t.Errorf("bad name: %d", code)
	}

	// Close releases waiting requests
	wait := fetch("/index.m3u8?_HLS_msn=5&_HLS_part=0")
	time.Sleep(50 * time.Millisecond)
	m.Close()
	if r := <-wait; r.code != http.StatusServiceUnavailable {
		t.Errorf("after Close: %d", r.code)
	}
	if err := m.WritePacket(pkts[len(pkts)-1]); err != nil && err != ErrClosed {
		t.Errorf("WritePacket after Close: %v", err)
	}
}

func TestStartsAtKeyFrameAndDropsOldTime(t *testing.T) {
	codecs, pkts := clip(t)
	m, _ := NewMuxer(codecs, Options{SegmentDuration: 400 * time.Millisecond, Segments: 10})
	// start with a P frame and repeat a frame later
	var in []av.Packet
	for i, p := range pkts {
		if i == 0 {
			continue
		}
		in = append(in, p)
		if i == 30 {
			in = append(in, pkts[5])
		}
	}
	skipped := false
	for _, p := range in {
		if !skipped && p.Idx == 0 {
			skipped = true // drop the first key frame: start at frame 1 (P)
			continue
		}
		m.WritePacket(p)
	}
	_, pl := get(t, m, "/index.m3u8")
	media := append([]byte(nil), m.Init()...)
	for _, s := range regexp.MustCompile(`seg/\d+\.m4s`).FindAllString(pl, -1) {
		_, b := get(t, m, "/"+s)
		media = append(media, b...)
	}
	probe(t, media, "h264")
}

func TestNoVideo(t *testing.T) {
	if _, err := NewMuxer([]av.CodecData{codec.NewPCMAlawCodecData()}, Options{}); err != ErrNoVideo {
		t.Fatalf("NewMuxer = %v", err)
	}
	codecs, _ := clip(t)
	m, err := NewMuxer([]av.CodecData{codecs[0], codec.NewPCMAlawCodecData(), codec.NewOpusCodecData(48000, av.CH_MONO)}, Options{})
	if err != nil || !strings.HasSuffix(m.Codecs(), ",opus") {
		t.Fatalf("G.711 skipped, Opus kept: %q %v", m.Codecs(), err)
	}
}
