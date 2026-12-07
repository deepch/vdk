package fmp4

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/codec/opusparser"
	"github.com/deepch/vdk/format/fmp4/fmp4io"
)

// loadH265 splits testdata/test.h265 (Annex B, one AUD per frame, 25 fps)
// into codec data and access units.
func loadH265(t *testing.T) (h265parser.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("testdata/test.h265")
	if err != nil {
		t.Fatal(err)
	}
	nalus, _ := h265parser.SplitNALUs(raw)
	var vps, sps, pps []byte
	var pkts []av.Packet
	var au [][]byte
	key := false
	flush := func() {
		if len(au) == 0 {
			return
		}
		var b []byte
		for _, n := range au {
			b = append(b, 0, 0, 0, 1)
			b = append(b, n...)
		}
		pkts = append(pkts, av.Packet{Idx: 0, IsKeyFrame: key, Data: b,
			Time: time.Duration(len(pkts)) * 40 * time.Millisecond})
		au, key = nil, false
	}
	for _, n := range nalus {
		switch typ := (n[0] >> 1) & 0x3f; typ {
		case h265parser.NAL_UNIT_ACCESS_UNIT_DELIMITER:
			flush()
		case h265parser.NAL_UNIT_VPS:
			vps = n
		case h265parser.NAL_UNIT_SPS:
			sps = n
		case h265parser.NAL_UNIT_PPS:
			pps = n
		default:
			if typ >= 16 && typ <= 21 {
				key = true
			}
			if typ < 32 {
				au = append(au, n)
			}
		}
	}
	flush()
	cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

func loadAAC(t *testing.T) (aacparser.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("testdata/test.aac")
	if err != nil {
		t.Fatal(err)
	}
	var cd aacparser.CodecData
	var pkts []av.Packet
	var samples int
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
		pkts = append(pkts, av.Packet{Idx: 1, Data: raw[hdr:flen],
			Time: time.Duration(samples) * time.Second / time.Duration(cd.SampleRate())})
		samples += n
		raw = raw[flen:]
	}
	return cd, pkts
}

func TestH265CodecTag(t *testing.T) {
	cd, _ := loadH265(t)
	// x265 Main profile: space 0, profile 1, compatibility 0x60000000 -> 6
	tag := cd.Tag()
	t.Logf("codec tag %s", tag)
	if !strings.HasPrefix(tag, "hvc1.1.6.L") {
		t.Fatalf("codec tag %q", tag)
	}
	var rec h265parser.AVCDecoderConfRecord
	if _, err := rec.Unmarshal(cd.AVCDecoderConfRecordBytes()); err != nil {
		t.Fatalf("hvcC round trip: %v", err)
	}
	if len(rec.VPS) != 1 || len(rec.SPS) != 1 || len(rec.PPS) != 1 || rec.LengthSizeMinusOne != 3 {
		t.Fatalf("hvcC round trip: %+v", rec)
	}
}

// TestMovieH265AAC writes H.265 + 44.1 kHz AAC as fMP4, then checks the init
// segment parses and, when ffmpeg is installed, that the file decodes.
func TestMovieH265AAC(t *testing.T) {
	vcd, vpkts := loadH265(t)
	acd, apkts := loadAAC(t)
	f, err := NewMovie([]av.CodecData{vcd, acd})
	if err != nil {
		t.Fatal(err)
	}
	_, _, init := f.MovieHeader()
	atoms, err := fmp4io.ReadFileAtoms(bytes.NewReader(init))
	if err != nil {
		t.Fatalf("init segment: %v", err)
	}
	var moov *fmp4io.Movie
	for _, a := range atoms {
		if m, ok := a.(*fmp4io.Movie); ok {
			moov = m
		}
	}
	if moov == nil || len(moov.Tracks) != 2 {
		t.Fatal("init segment: no moov with two tracks")
	}
	for _, tr := range moov.Tracks {
		sd := tr.Media.Info.Sample.SampleDesc
		switch {
		case sd.AVC1Desc != nil:
			if sd.AVC1Desc.Tag() != fmp4io.HVC1 || sd.AVC1Desc.Conf == nil || sd.AVC1Desc.Conf.Tag() != fmp4io.HVCC {
				t.Fatalf("video sample entry %v", sd.AVC1Desc.Tag())
			}
		case sd.MP4ADesc != nil:
			if ts := tr.Media.Header.TimeScale; ts != 44100 {
				t.Fatalf("audio timescale %d, want 44100", ts)
			}
		}
	}

	out := bytes.NewBuffer(append([]byte(nil), init...))
	ai := 0
	for i, vp := range vpkts {
		if vp.IsKeyFrame && i > 0 {
			frag, err := f.Fragment()
			if err != nil {
				t.Fatal(err)
			}
			out.Write(frag.Bytes)
		}
		for ai < len(apkts) && apkts[ai].Time <= vp.Time {
			f.WritePacket(apkts[ai])
			ai++
		}
		f.WritePacket(vp)
	}
	frag, _ := f.Fragment()
	out.Write(frag.Bytes)

	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	name := filepath.Join(t.TempDir(), "out.mp4")
	if err := os.WriteFile(name, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries",
		"stream=codec_name,codec_tag_string,sample_rate", "-of", "csv=p=0", name).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, probe)
	}
	got := string(probe)
	if !strings.Contains(got, "hevc,hvc1") || !strings.Contains(got, "aac,mp4a,44100") {
		t.Fatalf("ffprobe streams:\n%s", got)
	}
	dec, err := exec.Command("ffmpeg", "-v", "error", "-i", name, "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(dec)) > 0 {
		t.Fatalf("decode: %v\n%s", err, dec)
	}
}

// TestOpusSpecificBox checks the dOps box of an Opus track. Chrome rejects
// an init segment whose InputSampleRate differs from the sample entry's.
func TestOpusSpecificBox(t *testing.T) {
	for _, ch := range []int{1, 2} {
		f, err := NewTrack(opusparser.NewCodecData(ch))
		if err != nil {
			t.Fatal(err)
		}
		e := f.atom.Media.Info.Sample.SampleDesc.OpusDesc
		if e == nil || e.Conf == nil {
			t.Fatal("no Opus sample entry")
		}
		if e.Conf.InputSampleRate != 48000 || e.SampleRate != 48000 {
			t.Errorf("%d ch: dOps InputSampleRate %d, entry rate %v", ch, e.Conf.InputSampleRate, e.SampleRate)
		}
		if int(e.NumberOfChannels) != ch || int(e.Conf.OutputChannelCount) != ch {
			t.Errorf("%d ch: entry %d, dOps %d", ch, e.NumberOfChannels, e.Conf.OutputChannelCount)
		}
		b := make([]byte, e.Len())
		e.Marshal(b)
		i := bytes.Index(b, []byte("dOps"))
		if i < 0 || !bytes.Equal(b[i+8:i+12], []byte{0, 0, 0xbb, 0x80}) {
			t.Errorf("%d ch: dOps bytes % x", ch, b[i:])
		}
	}
}
