package mkv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/mkv/mkvio"
)

// video reads an Annex B file with one AUD per frame (25 fps). Packets stay
// Annex B, as RTSP and DVR-IP clients deliver them.
func video(t *testing.T, file string, hevc bool) (av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var params [3][]byte
	var pkts []av.Packet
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
		pkts = append(pkts, av.Packet{IsKeyFrame: key, Data: b, Time: time.Duration(len(pkts)) * 40 * time.Millisecond, Duration: 40 * time.Millisecond})
		au, key = nil, false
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
				au = append(au, n)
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
			au = append(au, n)
		}
	}
	flush()
	var cd av.CodecData
	if hevc {
		cd, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(params[0], params[1], params[2])
	} else {
		cd, err = h264parser.NewCodecDataFromSPSAndPPS(params[0], params[1])
	}
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

func aac(t *testing.T) (av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("../hls/testdata/test.aac")
	if err != nil {
		t.Fatal(err)
	}
	var cd aacparser.CodecData
	var pkts []av.Packet
	samples := 0
	for len(raw) > 0 {
		cfg, hdr, flen, n, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if cd.ConfigBytes == nil {
			cd, _ = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg)
		}
		pkts = append(pkts, av.Packet{Data: raw[hdr:flen], Time: time.Duration(samples) * time.Second / time.Duration(cd.SampleRate())})
		samples += n
		raw = raw[flen:]
	}
	return cd, pkts
}

// g711 makes n packets of 20 ms (160 samples at 8 kHz), as DVR-IP devices
// send them; L16 PCM uses 2 bytes per sample.
func g711(cd av.CodecData, n int) []av.Packet {
	size := 160
	if cd.Type() == av.PCM {
		size = 320
	}
	pkts := make([]av.Packet, n)
	for i := range pkts {
		data := make([]byte, size)
		for j := range data {
			data[j] = byte(i*7 + j)
		}
		pkts[i] = av.Packet{Data: data, Time: time.Duration(i) * 20 * time.Millisecond, Duration: 20 * time.Millisecond}
	}
	return pkts
}

// interleave merges per-stream packets by time and sets Idx.
func interleave(streams ...[]av.Packet) []av.Packet {
	var out []av.Packet
	for {
		best := -1
		for i, s := range streams {
			if len(s) > 0 && (best < 0 || s[0].Time < streams[best][0].Time) {
				best = i
			}
		}
		if best < 0 {
			return out
		}
		p := streams[best][0]
		p.Idx = int8(best)
		out = append(out, p)
		streams[best] = streams[best][1:]
	}
}

// memFile is an in-memory io.WriteSeeker.
type memFile struct {
	buf []byte
	pos int64
}

func (f *memFile) Write(b []byte) (int, error) {
	if end := f.pos + int64(len(b)); end > int64(len(f.buf)) {
		f.buf = append(f.buf, make([]byte, end-int64(len(f.buf)))...)
	}
	copy(f.buf[f.pos:], b)
	f.pos += int64(len(b))
	return len(b), nil
}

func (f *memFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += f.pos
	case io.SeekEnd:
		off += int64(len(f.buf))
	}
	if off < 0 {
		return 0, errors.New("negative position")
	}
	f.pos = off
	return off, nil
}

func mux(t *testing.T, w io.Writer, codecs []av.CodecData, pkts []av.Packet) {
	t.Helper()
	m := NewMuxer(w)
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
}

func demux(t *testing.T, d av.Demuxer) ([]av.CodecData, []av.Packet) {
	t.Helper()
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	var pkts []av.Packet
	for {
		p, err := d.ReadPacket()
		if err == io.EOF {
			return codecs, pkts
		}
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p)
	}
}

type testCase struct {
	name   string
	codecs []av.CodecData
	pkts   []av.Packet
}

func cases(t *testing.T) []testCase {
	h264, v264 := video(t, "../hls/testdata/test.h264", false)
	h265, v265 := video(t, "../fmp4/testdata/test.h265", true)
	a, apkts := aac(t)
	alaw, mulaw, pcm := codec.NewPCMAlawCodecData(), codec.NewPCMMulawCodecData(), codec.NewPCMCodecData()
	return []testCase{
		{"h264+aac", []av.CodecData{h264, a}, interleave(v264, apkts)},
		{"h265+aac", []av.CodecData{h265, a}, interleave(v265, apkts)},
		{"h264+alaw", []av.CodecData{h264, alaw}, interleave(v264, g711(alaw, 100))},
		{"h265+mulaw", []av.CodecData{h265, mulaw}, interleave(v265, g711(mulaw, 100))},
		{"alaw", []av.CodecData{alaw}, interleave(g711(alaw, 600))},
		{"pcm", []av.CodecData{pcm}, interleave(g711(pcm, 50))},
		{"aac", []av.CodecData{a}, interleave(apkts)},
	}
}

func check(t *testing.T, tc testCase, codecs []av.CodecData, pkts []av.Packet) {
	t.Helper()
	if len(codecs) != len(tc.codecs) {
		t.Fatalf("%d streams, want %d", len(codecs), len(tc.codecs))
	}
	for i, c := range codecs {
		if c.Type() != tc.codecs[i].Type() {
			t.Errorf("stream %d: %v, want %v", i, c.Type(), tc.codecs[i].Type())
		}
		if v, ok := c.(av.VideoCodecData); ok {
			w := tc.codecs[i].(av.VideoCodecData)
			if v.Width() != w.Width() || v.Height() != w.Height() {
				t.Errorf("stream %d: %dx%d, want %dx%d", i, v.Width(), v.Height(), w.Width(), w.Height())
			}
		}
		if a, ok := c.(av.AudioCodecData); ok {
			w := tc.codecs[i].(av.AudioCodecData)
			if a.SampleRate() != w.SampleRate() || a.ChannelLayout().Count() != w.ChannelLayout().Count() {
				t.Errorf("stream %d: %d Hz %v, want %d Hz %v", i, a.SampleRate(), a.ChannelLayout(), w.SampleRate(), w.ChannelLayout())
			}
		}
	}
	if c, ok := codecs[0].(h264parser.CodecData); ok && !bytes.Equal(c.AVCDecoderConfRecordBytes(), tc.codecs[0].(h264parser.CodecData).AVCDecoderConfRecordBytes()) {
		t.Error("avcC differs")
	}
	if len(pkts) != len(tc.pkts) {
		t.Fatalf("%d packets, want %d", len(pkts), len(tc.pkts))
	}
	keys := 0
	for i, p := range pkts {
		w := tc.pkts[i]
		wantData := w.Data
		if tc.codecs[w.Idx].Type().IsVideo() {
			wantData = lengthPrefixed(w.Data)
		}
		wantKey := w.IsKeyFrame || tc.codecs[w.Idx].Type().IsAudio()
		wantTime := w.Time / time.Millisecond * time.Millisecond
		if p.Idx != w.Idx || p.IsKeyFrame != wantKey || p.Time != wantTime || !bytes.Equal(p.Data, wantData) {
			t.Fatalf("packet %d: idx %d key %v time %v %d bytes, want idx %d key %v time %v %d bytes",
				i, p.Idx, p.IsKeyFrame, p.Time, len(p.Data), w.Idx, wantKey, wantTime, len(wantData))
		}
		if p.IsKeyFrame && tc.codecs[p.Idx].Type().IsVideo() {
			keys++
		}
	}
	if tc.codecs[0].Type().IsVideo() && keys == 0 {
		t.Error("no video keyframes")
	}
}

// topLevel lists the Segment children of a file.
func topLevel(t *testing.T, b []byte) (segment mkvio.Header, children []mkvio.Header) {
	t.Helper()
	r := mkvio.NewReader(bytes.NewReader(b))
	h, err := r.ReadHeader()
	if err != nil || h.ID != mkvio.EBML {
		t.Fatalf("EBML header: %v %x", err, h.ID)
	}
	r.Skip(h.Size)
	if segment, err = r.ReadHeader(); err != nil || segment.ID != mkvio.Segment {
		t.Fatalf("Segment: %v %x", err, segment.ID)
	}
	for {
		h, err := r.ReadHeader()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, h)
		if h.Size == mkvio.UnknownSize {
			if h.ID != mkvio.Cluster {
				t.Fatalf("element %x of unknown size", h.ID)
			}
			continue // enter the live cluster
		}
		if h.ID == mkvio.Cluster || h.ID == mkvio.Cues || h.ID == mkvio.SeekHead || h.ID == mkvio.Void ||
			h.ID == mkvio.Info || h.ID == mkvio.Tracks {
			r.Skip(h.Size)
			continue
		}
		r.Skip(h.Size) // live cluster children
	}
}

func count(hs []mkvio.Header, id uint32) (n int) {
	for _, h := range hs {
		if h.ID == id {
			n++
		}
	}
	return
}

func TestRoundTripFile(t *testing.T) {
	for _, tc := range cases(t) {
		t.Run(tc.name, func(t *testing.T) {
			f := &memFile{}
			mux(t, f, tc.codecs, tc.pkts)
			seg, children := topLevel(t, f.buf)
			if seg.Size == mkvio.UnknownSize || seg.End() != int64(len(f.buf)) {
				t.Errorf("Segment size %d, file ends at %d", seg.Size, len(f.buf))
			}
			if children[0].ID != mkvio.SeekHead || count(children, mkvio.Cues) != 1 || count(children, mkvio.Cluster) == 0 {
				t.Errorf("top-level elements %v", children)
			}
			codecs, pkts := demux(t, NewDemuxer(bytes.NewReader(f.buf)))
			check(t, tc, codecs, pkts)
			// the same file read as a plain stream
			codecs, pkts = demux(t, NewDemuxer(bytes.NewBuffer(f.buf)))
			check(t, tc, codecs, pkts)
		})
	}
}

func TestRoundTripLive(t *testing.T) {
	for _, tc := range cases(t) {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			m := NewMuxer(&buf)
			if !m.Live() {
				t.Fatal("not live on an io.Writer")
			}
			if err := m.WriteHeader(tc.codecs); err != nil {
				t.Fatal(err)
			}
			for _, p := range tc.pkts {
				before := buf.Len()
				if err := m.WritePacket(p); err != nil {
					t.Fatal(err)
				}
				if buf.Len() < before+len(p.Data) {
					t.Fatal("packet was not written through")
				}
			}
			if err := m.WriteTrailer(); err != nil {
				t.Fatal(err)
			}
			seg, children := topLevel(t, buf.Bytes())
			if seg.Size != mkvio.UnknownSize || count(children, mkvio.Cues) != 0 {
				t.Errorf("live Segment size %d, children %v", seg.Size, children)
			}
			codecs, pkts := demux(t, NewDemuxer(&buf))
			check(t, tc, codecs, pkts)
		})
	}
}

// TestClusters checks that clusters start on video keyframes and that
// Cues point at them.
func TestClusters(t *testing.T) {
	tc := cases(t)[2] // h264+alaw
	f := &memFile{}
	mux(t, f, tc.codecs, tc.pkts)
	_, children := topLevel(t, f.buf)
	var segData int64 = -1
	r := mkvio.NewReader(bytes.NewReader(f.buf))
	h, _ := r.ReadHeader()
	r.Skip(h.Size)
	h, _ = r.ReadHeader()
	segData = h.DataPos
	clusters := map[int64]bool{}
	for _, c := range children {
		if c.ID != mkvio.Cluster {
			continue
		}
		clusters[c.Pos-segData] = true
		els, err := mkvio.Children(f.buf[c.DataPos:c.End()])
		if err != nil {
			t.Fatal(err)
		}
		if els[0].ID != mkvio.Timestamp {
			t.Fatal("cluster does not start with its Timestamp")
		}
		for _, el := range els[1:] {
			blk, err := mkvio.ParseBlock(el.Data)
			if err != nil {
				t.Fatal(err)
			}
			if blk.Track == 1 {
				if !blk.Keyframe() {
					t.Error("cluster starts with a video block that is not a keyframe")
				}
				break
			}
		}
	}
	var cues mkvio.Header
	for _, c := range children {
		if c.ID == mkvio.Cues {
			cues = c
		}
	}
	points, err := mkvio.Children(f.buf[cues.DataPos:cues.End()])
	if err != nil || len(points) == 0 {
		t.Fatal(err, len(points))
	}
	for _, p := range points {
		els, _ := mkvio.Children(p.Data)
		pos, _ := mkvio.Children(els[1].Data)
		off, _ := mkvio.Uint(pos[1].Data)
		if !clusters[int64(off)] {
			t.Errorf("cue points at %d, not a cluster", off)
		}
	}
}

// TestDVRIPToMKV copies a stream as a DVR-IP camera sends it (H.264 Annex
// B and G.711 A-law in 20 ms frames) into an .mkv file with avutil.CopyFile,
// through the registered handler, and reads it back with avutil.Open.
func TestDVRIPToMKV(t *testing.T) {
	h264, v := video(t, "../hls/testdata/test.h264", false)
	alaw := codec.NewPCMAlawCodecData()
	src := &fakeDVRIP{codecs: []av.CodecData{h264, alaw}, pkts: interleave(v, g711(alaw, 100))}

	handlers := &avutil.Handlers{}
	handlers.Add(Handler)
	handlers.Add(WebMHandler)
	path := filepath.Join(t.TempDir(), "dvrip.mkv")
	dst, err := handlers.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := avutil.CopyFile(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}

	in, err := handlers.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	codecs, pkts := demux(t, in)
	check(t, testCase{codecs: src.codecs, pkts: src.pkts}, codecs, pkts)

	// .webm opens for reading, probe finds Matroska under another name
	webm := filepath.Join(t.TempDir(), "x.webm")
	b, _ := os.ReadFile(path)
	os.WriteFile(webm, b, 0o644)
	in2, err := handlers.Open(webm)
	if err != nil {
		t.Fatal(err)
	}
	in2.Close()
	if _, err := handlers.Create(webm); err == nil {
		t.Error(".webm opened for writing")
	}
}

// fakeDVRIP is an av.Demuxer that plays back packets as a DVR-IP client
// returns them.
type fakeDVRIP struct {
	codecs []av.CodecData
	pkts   []av.Packet
	i      int
}

func (f *fakeDVRIP) Streams() ([]av.CodecData, error) { return f.codecs, nil }

func (f *fakeDVRIP) ReadPacket() (av.Packet, error) {
	if f.i == len(f.pkts) {
		return av.Packet{}, io.EOF
	}
	f.i++
	return f.pkts[f.i-1], nil
}

func TestFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	want := map[string]string{
		"h264+aac": "h264,aac", "h265+aac": "hevc,aac", "h264+alaw": "h264,pcm_alaw",
		"h265+mulaw": "hevc,pcm_mulaw", "alaw": "pcm_alaw", "pcm": "pcm_s16be", "aac": "aac",
	}
	for _, tc := range cases(t) {
		for _, live := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/live=%v", tc.name, live), func(t *testing.T) {
				var b []byte
				if live {
					var buf bytes.Buffer
					mux(t, &buf, tc.codecs, tc.pkts)
					b = buf.Bytes()
				} else {
					f := &memFile{}
					mux(t, f, tc.codecs, tc.pkts)
					b = f.buf
				}
				path := filepath.Join(t.TempDir(), "out.mkv")
				if err := os.WriteFile(path, b, 0o644); err != nil {
					t.Fatal(err)
				}
				out, err := exec.Command("ffprobe", "-v", "error", "-count_packets",
					"-show_entries", "stream=codec_name,nb_read_packets", "-of", "csv=p=0", path).CombinedOutput()
				if err != nil {
					t.Fatalf("%v %s", err, out)
				}
				var names []string
				lines := strings.Split(strings.TrimSpace(string(out)), "\n")
				for i, line := range lines {
					f := strings.Split(line, ",")
					names = append(names, f[0])
					n := 0
					for _, p := range tc.pkts {
						if int(p.Idx) == i {
							n++
						}
					}
					if len(f) < 2 || f[1] != fmt.Sprint(n) {
						t.Errorf("stream %d: %q, want %d packets", i, line, n)
					}
				}
				if got := strings.Join(names, ","); got != want[tc.name] {
					t.Errorf("codecs %s, want %s", got, want[tc.name])
				}
				// decode everything: no errors
				out, err = exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
				if err != nil || len(bytes.TrimSpace(out)) > 0 {
					t.Errorf("ffmpeg decode: %v %s", err, out)
				}
			})
		}
	}
}

// TestMalformed feeds truncated and corrupted files: errors, no panics.
func TestMalformed(t *testing.T) {
	tc := cases(t)[0]
	f := &memFile{}
	mux(t, f, tc.codecs, tc.pkts)
	good := f.buf
	read := func(b []byte) (err error) {
		d := NewDemuxer(bytes.NewReader(b))
		if _, err = d.Streams(); err != nil {
			return err
		}
		for {
			if _, err = d.ReadPacket(); err != nil {
				return err
			}
		}
	}
	for n := 0; n < len(good); n += 1 + n/16 {
		if err := read(good[:n]); err == nil {
			t.Fatalf("truncated at %d: no error", n)
		}
	}
	for i := 0; i < len(good); i += 7 {
		b := append([]byte(nil), good...)
		b[i] ^= 0xA5
		read(b)
	}
	if err := read([]byte("not a matroska file at all")); !errors.Is(err, ErrNotMatroska) {
		t.Errorf("garbage: %v", err)
	}
	if err := read(nil); !errors.Is(err, ErrNotMatroska) {
		t.Errorf("empty: %v", err)
	}
}

func TestMuxerErrors(t *testing.T) {
	m := NewMuxer(&bytes.Buffer{})
	if err := m.WritePacket(av.Packet{}); err != ErrHeaderNotWritten {
		t.Error(err)
	}
	if err := m.WriteHeader([]av.CodecData{codec.NewSpeexCodecData(8000, av.CH_MONO)}); err == nil {
		t.Error("Speex accepted")
	}
	m = NewMuxer(&bytes.Buffer{})
	if err := m.WriteHeader([]av.CodecData{codec.NewPCMAlawCodecData()}); err != nil {
		t.Fatal(err)
	}
	if err := m.WritePacket(av.Packet{Idx: 1}); err == nil {
		t.Error("packet for a missing stream accepted")
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	if err := m.WritePacket(av.Packet{}); err != ErrTrailerWritten {
		t.Error(err)
	}
}

// TestReadFFmpeg reads files that ffmpeg writes and compares the packet
// counts with ffprobe.
func TestReadFFmpeg(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for _, tc := range []struct {
		name  string
		args  []string
		types []av.CodecType
	}{
		{"h264+aac.mkv", []string{"-r", "25", "-i", "../hls/testdata/test.h264", "-i", "../hls/testdata/test.aac", "-c", "copy"}, []av.CodecType{av.H264, av.AAC}},
		{"h265.mkv", []string{"-r", "25", "-i", "../fmp4/testdata/test.h265", "-c", "copy"}, []av.CodecType{av.H265}},
		{"h264+mulaw.mkv", []string{"-r", "25", "-i", "../hls/testdata/test.h264", "-f", "lavfi", "-i", "sine=d=2:r=8000",
			"-c:v", "copy", "-c:a", "pcm_mulaw"}, []av.CodecType{av.H264, av.PCM_MULAW}},
		{"alaw.mkv", []string{"-f", "lavfi", "-i", "sine=d=2:r=8000", "-c:a", "pcm_alaw"}, []av.CodecType{av.PCM_ALAW}},
		{"pcm.mkv", []string{"-f", "lavfi", "-i", "sine=d=2:r=8000", "-c:a", "pcm_s16be"}, []av.CodecType{av.PCM}},
		{"opus.webm", []string{"-f", "lavfi", "-i", "sine=d=2", "-c:a", "libopus"}, []av.CodecType{av.OPUS}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.name)
			args := append(append([]string{"-v", "error", "-y"}, tc.args...), path)
			if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				t.Skipf("ffmpeg cannot write it: %v %s", err, out)
			}
			out, err := exec.Command("ffprobe", "-v", "error", "-count_packets",
				"-show_entries", "stream=nb_read_packets", "-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			// stdout only: some ffprobe builds warn about Opus packets on stderr
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			codecs, pkts := demux(t, NewDemuxer(f))
			if len(codecs) != len(tc.types) {
				t.Fatalf("%d streams, want %d", len(codecs), len(tc.types))
			}
			n := make([]int, len(codecs))
			last := make([]time.Duration, len(codecs))
			for _, p := range pkts {
				if p.Time < last[p.Idx] && codecs[p.Idx].Type().IsAudio() {
					t.Errorf("stream %d: time goes back from %v to %v", p.Idx, last[p.Idx], p.Time)
				}
				n[p.Idx]++
				last[p.Idx] = p.Time
				if n[p.Idx] == 1 && !p.IsKeyFrame {
					t.Errorf("stream %d: first packet is not a keyframe", p.Idx)
				}
			}
			var got []string
			for i, c := range codecs {
				if c.Type() != tc.types[i] {
					t.Errorf("stream %d: %v, want %v", i, c.Type(), tc.types[i])
				}
				got = append(got, fmt.Sprint(n[i]))
			}
			if want := strings.TrimSpace(string(out)); strings.Join(got, "\n") != want {
				t.Errorf("packets %v, ffprobe %q", got, want)
			}
		})
	}
}

func TestOpusRoundTrip(t *testing.T) {
	cd := codec.NewOpusCodecData(48000, av.CH_STEREO)
	var pkts []av.Packet
	for i := 0; i < 100; i++ {
		// TOC: CELT 20 ms, one frame
		pkts = append(pkts, av.Packet{Data: []byte{0xFC, byte(i), 1, 2, 3}, Time: time.Duration(i) * 20 * time.Millisecond})
	}
	tc := testCase{"opus", []av.CodecData{cd}, pkts}
	f := &memFile{}
	mux(t, f, tc.codecs, tc.pkts)
	codecs, got := demux(t, NewDemuxer(bytes.NewReader(f.buf)))
	check(t, tc, codecs, got)
	if got[0].Duration != 20*time.Millisecond {
		t.Errorf("duration %v", got[0].Duration)
	}
}
