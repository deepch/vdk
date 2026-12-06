package flv

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/flv/flvio"
)

// clip reads an Annex B file with one AUD per frame (25 fps) and
// ../hls/testdata/test.aac, interleaved by time. Video stays Annex B, as
// the RTSP client delivers H.265.
func clip(t *testing.T, file string, hevc bool) ([]av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var params [3][]byte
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
	var vcd av.CodecData
	if hevc {
		vcd, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(params[0], params[1], params[2])
	} else {
		vcd, err = h264parser.NewCodecDataFromSPSAndPPS(params[0], params[1])
	}
	if err != nil {
		t.Fatal(err)
	}

	raw, err = os.ReadFile("../hls/testdata/test.aac")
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
		audio = append(audio, av.Packet{Idx: 1, Data: raw[hdr:flen], Time: time.Duration(samples) * time.Second / time.Duration(acd.SampleRate())})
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

func videoFrames(pkts []av.Packet) (n int) {
	for _, p := range pkts {
		if p.Idx == 0 {
			n++
		}
	}
	return n
}

func mux(t *testing.T, codecs []av.CodecData, pkts []av.Packet) []byte {
	t.Helper()
	var buf bytes.Buffer
	m := NewMuxer(&buf)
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
	return buf.Bytes()
}

func TestRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		hevc       bool
	}{{"h264", "../hls/testdata/test.h264", false}, {"h265", "../fmp4/testdata/test.h265", true}} {
		t.Run(tc.name, func(t *testing.T) {
			codecs, pkts := clip(t, tc.file, tc.hevc)
			data := mux(t, codecs, pkts)
			d := NewDemuxer(bytes.NewReader(data))
			got, err := d.Streams()
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].Type() != codecs[0].Type() || got[1].Type() != av.AAC {
				t.Fatalf("streams %v", got)
			}
			n := 0
			for {
				p, err := d.ReadPacket()
				if err != nil {
					break
				}
				if p.Idx == 0 {
					if _, typ := h264parser.SplitNALUs(p.Data); typ != h264parser.NALU_AVCC {
						t.Fatalf("frame %d is not length-prefixed", n)
					}
					n++
				}
			}
			if want := videoFrames(pkts); n != want {
				t.Fatalf("%d video frames, want %d", n, want)
			}
			if tc.hevc && !bytes.Contains(data, []byte("hvc1")) {
				t.Fatal("no Enhanced RTMP FourCC")
			}
		})
	}
}

func TestEnhancedHeader(t *testing.T) {
	b := make([]byte, flvio.MaxTagSubHeaderLength)
	for _, tag := range []flvio.Tag{
		{Type: flvio.TAG_VIDEO, FourCC: flvio.FourCCHEVC, FrameType: flvio.FRAME_KEY, AVCPacketType: flvio.AVC_SEQHDR},
		{Type: flvio.TAG_VIDEO, FourCC: flvio.FourCCHEVC, FrameType: flvio.FRAME_INTER, AVCPacketType: flvio.AVC_NALU, CompositionTime: 80},
		{Type: flvio.TAG_VIDEO, FourCC: flvio.FourCCHEVC, FrameType: flvio.FRAME_KEY, AVCPacketType: flvio.AVC_NALU},
	} {
		n := tag.FillHeader(b)
		if b[0]&0x80 == 0 || string(b[1:5]) != "hvc1" {
			t.Fatalf("header % x", b[:n])
		}
		got := flvio.Tag{Type: flvio.TAG_VIDEO}
		m, err := got.ParseHeader(b[:n])
		if err != nil || m != n {
			t.Fatal(m, n, err)
		}
		if got.FourCC != tag.FourCC || got.FrameType != tag.FrameType || got.AVCPacketType != tag.AVCPacketType ||
			got.CompositionTime != tag.CompositionTime || got.CodecID != flvio.VIDEO_H265 {
			t.Fatalf("parsed %+v, want %+v", got, tag)
		}
	}
}

// ffprobe reads the file as H.265 only with the Enhanced RTMP header.
func TestFFprobe(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	for _, tc := range []struct{ file, want string }{
		{"../hls/testdata/test.h264", "h264"},
		{"../fmp4/testdata/test.h265", "hevc"},
	} {
		codecs, pkts := clip(t, tc.file, tc.want == "hevc")
		path := filepath.Join(t.TempDir(), "out.flv")
		if err := os.WriteFile(path, mux(t, codecs, pkts), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-select_streams", "v",
			"-show_entries", "stream=codec_name,nb_read_frames", "-of", "csv=p=0", path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", tc.want, err, out)
		}
		want := fmt.Sprintf("%s,%d", tc.want, videoFrames(pkts))
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("ffprobe: %q, want %s", got, want)
		}
	}
}
