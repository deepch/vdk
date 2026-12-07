package mp4f

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/mp4/mp4io"
)

// clip returns the H.264 test clip (25 fps, AVCC) and 20 ms G.711
// packets over the same time, interleaved, with the audio as stream
// audioIdx.
func clip(t *testing.T, acd av.CodecData, audioIdx int8) ([]av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("../hls/testdata/test.h264")
	if err != nil {
		t.Fatal(err)
	}
	videoIdx := 1 - audioIdx
	var sps, pps, au []byte
	var video []av.Packet
	key := false
	flush := func() {
		if len(au) > 0 {
			video = append(video, av.Packet{Idx: videoIdx, IsKeyFrame: key, Data: au, Time: time.Duration(len(video)) * 40 * time.Millisecond})
		}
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
			au = append(au, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
			au = append(au, n...)
		}
	}
	flush()
	vcd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	var pkts []av.Packet
	ai := 0
	for _, v := range video {
		for ; time.Duration(ai)*20*time.Millisecond <= v.Time; ai++ {
			b := make([]byte, 160)
			for i := range b {
				b[i] = byte(ai + i)
			}
			pkts = append(pkts, av.Packet{Idx: audioIdx, Data: b, Time: time.Duration(ai) * 20 * time.Millisecond})
		}
		pkts = append(pkts, v)
	}
	codecs := make([]av.CodecData, 2)
	codecs[videoIdx], codecs[audioIdx] = vcd, acd
	return codecs, pkts
}

// mux runs the packets through the MSE muxer and returns the codec
// string, the init segment and init + fragments as one file.
func mux(t *testing.T, g711 bool, codecs []av.CodecData, pkts []av.Packet) (string, []byte, []byte) {
	t.Helper()
	m := NewMuxer(nil)
	m.SetG711(g711)
	if err := m.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	meta, init := m.GetInit(codecs)
	file := append([]byte(nil), init...)
	for _, p := range pkts {
		got, buf, err := m.WritePacket(p, false)
		if err != nil {
			t.Fatal(err)
		}
		if got {
			file = append(file, buf...)
		}
	}
	return meta, init, file
}

func initTracks(t *testing.T, init []byte) []*mp4io.Track {
	t.Helper()
	atoms, err := mp4io.ReadFileAtoms(bytes.NewReader(init))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range atoms {
		if m, ok := a.(*mp4io.Movie); ok {
			return m.Tracks
		}
	}
	t.Fatal("no moov")
	return nil
}

// TestG711Default checks that without SetG711 a G.711 track is left out
// of the init segment and the codec string, also when it is the first
// stream, and the video still goes to track 1.
func TestG711Default(t *testing.T) {
	for _, audioIdx := range []int8{0, 1} {
		codecs, pkts := clip(t, codec.NewPCMAlawCodecData(), audioIdx)
		meta, init, file := mux(t, false, codecs, pkts)
		if !strings.HasPrefix(meta, "avc1.") || strings.Contains(meta, ",") {
			t.Fatalf("audio %d: codec string %q", audioIdx, meta)
		}
		if tracks := initTracks(t, init); len(tracks) != 1 || tracks[0].Media.Info.Sample.SampleDesc.AVC1Desc == nil {
			t.Fatalf("audio %d: init tracks %v", audioIdx, tracks)
		}
		if _, err := exec.LookPath("ffprobe"); err != nil {
			continue
		}
		out := probe(t, file, "v", "stream=codec_name,nb_read_packets")
		if !strings.HasPrefix(out, "h264,") || out == "h264,0" {
			t.Fatalf("audio %d: ffprobe %q", audioIdx, out)
		}
	}
}

func probe(t *testing.T, file []byte, sel, entries string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.mp4")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", sel, "-count_packets",
		"-show_entries", entries, "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestG711Enabled checks the 'alaw' / 'ulaw' track with SetG711: codec
// string, sample entry, 8 kHz timescale, and with ffmpeg installed that
// every sample lasts its size and the file decodes.
func TestG711Enabled(t *testing.T) {
	for _, tc := range []struct {
		cd                av.AudioCodecData
		tag               mp4io.Tag
		codecString, name string
	}{
		{codec.NewPCMAlawCodecData(), mp4io.ALAW, "alaw", "pcm_alaw"},
		{codec.NewPCMMulawCodecData(), mp4io.ULAW, "ulaw", "pcm_mulaw"},
	} {
		t.Run(tc.codecString, func(t *testing.T) {
			codecs, pkts := clip(t, tc.cd, 1)
			meta, init, file := mux(t, true, codecs, pkts)
			if !strings.HasPrefix(meta, "avc1.") || !strings.HasSuffix(meta, ","+tc.codecString) {
				t.Fatalf("codec string %q", meta)
			}
			tracks := initTracks(t, init)
			if len(tracks) != 2 {
				t.Fatalf("%d tracks", len(tracks))
			}
			e := tracks[1].Media.Info.Sample.SampleDesc.G711Desc
			if e == nil || e.Tag() != tc.tag || e.NumberOfChannels != 1 || e.SampleRate != 8000 {
				t.Fatalf("sample entry %+v", e)
			}
			if ts := tracks[1].Media.Header.TimeScale; ts != 8000 {
				t.Fatalf("timescale %d", ts)
			}
			for _, tool := range []string{"ffmpeg", "ffprobe"} {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skip("no " + tool)
				}
			}
			out := probe(t, file, "a", "stream=codec_name,codec_tag_string,sample_rate,channels,duration_ts,nb_read_packets")
			f := strings.Split(out, ",")
			if len(f) != 6 || f[0] != tc.name || f[1] != tc.codecString || f[2] != "8000" || f[3] != "1" {
				t.Fatalf("ffprobe %q", out)
			}
			if n, _ := strconv.Atoi(f[5]); n == 0 || f[4] != strconv.Itoa(160*n) {
				t.Fatalf("ffprobe %q: want duration_ts 160 x packets", out)
			}
			path := filepath.Join(t.TempDir(), "dec.mp4")
			os.WriteFile(path, file, 0o644)
			msg, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a", "-f", "null", "-").CombinedOutput()
			if err != nil || len(bytes.TrimSpace(msg)) > 0 {
				t.Fatalf("decode: %v\n%s", err, msg)
			}
		})
	}
}
