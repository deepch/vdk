package mp4f

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// h265Clip returns the H.265 test clip (160x96, 25 fps, 10 frames, AVCC).
// With slices > 1 every frame is sent as that many packets with the same
// time, one per slice NAL unit, as the RTSP client delivers them; the
// clip has one slice per frame, so the extra packets repeat it.
func h265Clip(t *testing.T) (h265parser.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("../fmp4/testdata/test.h265")
	if err != nil {
		t.Fatal(err)
	}
	var params [3][]byte
	var pkts []av.Packet
	var au []byte
	key := false
	flush := func() {
		if len(au) > 0 {
			pkts = append(pkts, av.Packet{IsKeyFrame: key, Data: au, Time: time.Duration(len(pkts)) * 40 * time.Millisecond})
		}
		au, key = nil, false
	}
	nalus, _ := h265parser.SplitNALUs(raw)
	for _, n := range nalus {
		switch typ := (n[0] >> 1) & 0x3f; {
		case typ == h265parser.NAL_UNIT_ACCESS_UNIT_DELIMITER:
			flush()
		case typ >= 32 && typ <= 34:
			params[typ-32] = n
		case typ < 32:
			key = key || (typ >= 16 && typ <= 21)
			au = append(au, avcc(n)...)
		}
	}
	flush()
	cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(params[0], params[1], params[2])
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

func avcc(nalus ...[]byte) (b []byte) {
	for _, n := range nalus {
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return
}

// h264Params returns the SPS and PPS of the H.264 test clip.
func h264Params(t *testing.T) (sps, pps []byte) {
	t.Helper()
	codecs, _ := clip(t, aacCodec(t), 1)
	cd := codecs[0].(h264parser.CodecData)
	return cd.SPS(), cd.PPS()
}

func aacCodec(t *testing.T) aacparser.CodecData {
	t.Helper()
	cd, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRateIndex: 3, ChannelConfig: 1, // 48 kHz mono
	})
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

// TestInitH264WithoutSPS is issue #106: the RTSP client hands out an empty
// h264parser.CodecData while it waits for SPS and PPS in the stream, and
// GetInit made the codec string "avc1.000000", which addSourceBuffer
// rejects. Now the init segment is refused until the codec data has an SPS.
func TestInitH264WithoutSPS(t *testing.T) {
	m := NewMuxer(nil)
	codecs := []av.CodecData{h264parser.CodecData{}}
	if err := m.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	if meta, init, err := m.InitSegment(codecs); err == nil {
		t.Fatalf("InitSegment without SPS: %q, %d bytes, no error", meta, len(init))
	}
	if meta, init := m.GetInit(codecs); meta != "" || len(init) != 0 {
		t.Fatalf("GetInit without SPS: %q, %d bytes", meta, len(init))
	}
	if meta, _ := m.GetInit(nil); meta != "" {
		t.Fatalf("GetInit without streams: %q", meta)
	}
	h265 := []av.CodecData{h265parser.CodecData{}}
	m.WriteHeader(h265)
	if meta, _, err := m.InitSegment(h265); err == nil {
		t.Fatalf("InitSegment for H.265 without parameter sets: %q, no error", meta)
	}
}

// TestInitH264CodecString checks that the avc1 string comes from the SPS
// (profile_idc, constraint flags, level_idc), also when the record header
// fields of the codec data are not filled in.
func TestInitH264CodecString(t *testing.T) {
	sps, pps := h264Params(t)
	want := fmt.Sprintf("avc1.%02X%02X%02X", sps[1], sps[2], sps[3])
	full, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	noHeader := full
	noHeader.RecordInfo.AVCProfileIndication, noHeader.RecordInfo.ProfileCompatibility, noHeader.RecordInfo.AVCLevelIndication = 0, 0, 0
	onlyRecord := h264parser.CodecData{Record: full.Record}
	for name, cd := range map[string]h264parser.CodecData{"full": full, "no record header": noHeader, "only record bytes": onlyRecord} {
		m := NewMuxer(nil)
		m.WriteHeader([]av.CodecData{cd})
		meta, init, err := m.InitSegment([]av.CodecData{cd})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if meta != want {
			t.Fatalf("%s: codec string %q, want %q", name, meta, want)
		}
		e := initTracks(t, init)[0].Media.Info.Sample.SampleDesc.AVC1Desc
		if e == nil || e.Width != 160 || e.Conf == nil || len(e.Conf.Data) < 7 || e.Conf.Data[1] != sps[1] || e.Conf.Data[3] != sps[3] {
			t.Fatalf("%s: avc1 entry %+v", name, e)
		}
	}
}

// TestInitH265 is issue #76: the codec string was the fixed
// "hev1.1.6.L120.90" whatever the stream, while the sample entry is hvc1.
func TestInitH265(t *testing.T) {
	cd, _ := h265Clip(t)
	m := NewMuxer(nil)
	m.WriteHeader([]av.CodecData{cd})
	meta, init, err := m.InitSegment([]av.CodecData{cd})
	if err != nil {
		t.Fatal(err)
	}
	if want := "hvc1.1.6.L30.90"; meta != want || cd.Tag() != want {
		t.Fatalf("codec string %q, Tag %q, want %q", meta, cd.Tag(), want)
	}
	tr := initTracks(t, init)[0]
	e := tr.Media.Info.Sample.SampleDesc.HV1Desc
	if e == nil || e.Width != 160 || e.Height != 96 || e.Conf == nil || !bytes.Equal(e.Conf.Data, cd.AVCDecoderConfRecordBytes()) {
		t.Fatalf("hvc1 entry %+v", e)
	}
	if !bytes.Contains(init, []byte("hvc1")) || bytes.Contains(init, []byte("hev1")) {
		t.Fatal("sample entry is not hvc1")
	}
	if tr.Header.TrackWidth != 160 || tr.Header.TrackHeight != 96 {
		t.Fatalf("tkhd %vx%v", tr.Header.TrackWidth, tr.Header.TrackHeight)
	}
}

// sample is one trun entry with its decode time.
type sample struct {
	dts, dur, size, flags, cts uint32
}

// fragments parses the moof boxes of data (init segment and fragments)
// per ISO/IEC 14496-12: tfdt, trun with its optional fields, and checks
// that every trun data offset points into the following mdat.
func fragments(t *testing.T, data []byte) map[uint32][]sample {
	t.Helper()
	out := map[uint32][]sample{}
	for pos := 0; pos+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[pos:]))
		typ := string(data[pos+4 : pos+8])
		if size < 8 || pos+size > len(data) {
			t.Fatalf("box %q at %d: size %d", typ, pos, size)
		}
		if typ == "moof" {
			moof := data[pos : pos+size]
			if pos+size+8 > len(data) || string(data[pos+size+4:pos+size+8]) != "mdat" {
				t.Fatal("moof not followed by mdat")
			}
			mdatSize := int(binary.BigEndian.Uint32(data[pos+size:]))
			for tp := 16 + 8; tp+8 <= len(moof); { // after mfhd
				tsize := int(binary.BigEndian.Uint32(moof[tp:]))
				traf := moof[tp+8 : tp+tsize]
				var track, dts uint32
				for bp := 0; bp+8 <= len(traf); {
					bsize := int(binary.BigEndian.Uint32(traf[bp:]))
					box := traf[bp+8 : bp+bsize]
					switch string(traf[bp+4 : bp+8]) {
					case "tfhd":
						track = binary.BigEndian.Uint32(box[4:])
					case "tfdt":
						if box[0] == 1 {
							dts = uint32(binary.BigEndian.Uint64(box[4:]))
						} else {
							dts = binary.BigEndian.Uint32(box[4:])
						}
					case "trun":
						flags := binary.BigEndian.Uint32(box) & 0xffffff
						count := int(binary.BigEndian.Uint32(box[4:]))
						p := 8
						var offset, first uint32
						if flags&0x1 != 0 {
							offset = binary.BigEndian.Uint32(box[p:])
							p += 4
						}
						hasFirst := flags&0x4 != 0
						if hasFirst {
							first = binary.BigEndian.Uint32(box[p:])
							p += 4
						}
						var total uint32
						for i := 0; i < count; i++ {
							var s sample
							s.dts = dts
							for _, f := range []struct {
								bit uint32
								v   *uint32
							}{{0x100, &s.dur}, {0x200, &s.size}, {0x400, &s.flags}, {0x800, &s.cts}} {
								if flags&f.bit != 0 {
									*f.v = binary.BigEndian.Uint32(box[p:])
									p += 4
								}
							}
							if i == 0 && hasFirst {
								s.flags = first
							}
							dts += s.dur
							total += s.size
							out[track] = append(out[track], s)
						}
						if p != len(box) {
							t.Fatalf("trun: %d bytes left", len(box)-p)
						}
						if int(offset) != size+8 || int(total) != mdatSize-8 {
							t.Fatalf("trun data offset %d, samples %d bytes; moof %d, mdat %d", offset, total, size, mdatSize)
						}
					}
					bp += bsize
				}
				tp += tsize
			}
		}
		pos += size
	}
	return out
}

// TestFragmentTiming: every sample lasts until the next one of its track,
// key frames and only key frames are sync samples, and the slices of a
// frame (packets with the same time) make one sample. Before, the first
// sample lasted 0, each sample got the gap before it, the first sample of
// every fragment was flagged a key frame, and each slice was a sample of
// its own lasting 0: two samples at one time, which Safari does not take.
func TestFragmentTiming(t *testing.T) {
	cd, frames := h265Clip(t)
	var pkts []av.Packet
	for _, f := range frames { // three slice packets per frame
		for i := 0; i < 3; i++ {
			pkts = append(pkts, f)
		}
	}
	m := NewMuxer(nil)
	m.SetMaxFrames(2)
	m.WriteHeader([]av.CodecData{cd})
	_, init, err := m.InitSegment([]av.CodecData{cd})
	if err != nil {
		t.Fatal(err)
	}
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
	samples := fragments(t, file)[1]
	if len(samples) < 6 {
		t.Fatalf("%d samples", len(samples))
	}
	for i, s := range samples {
		if s.dur != 3600 || s.dts != uint32(i)*3600 {
			t.Fatalf("sample %d: dts %d duration %d, want %d %d", i, s.dts, s.dur, i*3600, 3600)
		}
		if want := 3 * len(frames[i].Data); int(s.size) != want {
			t.Fatalf("sample %d: %d bytes, want the 3 slices, %d", i, s.size, want)
		}
		if sync := s.flags&0x00010000 == 0; sync != frames[i].IsKeyFrame {
			t.Fatalf("sample %d: flags %08x, key frame %v", i, s.flags, frames[i].IsKeyFrame)
		}
	}
}

// TestH265Decode muxes the H.265 clip with AAC and has ffprobe and ffmpeg
// read it: hvc1 with the right profile, frame times 40 ms apart, no
// decode errors.
func TestH265Decode(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	cd, frames := h265Clip(t)
	acd := aacCodec(t)
	codecs := []av.CodecData{cd, acd}
	var pkts []av.Packet
	ai := 0
	for _, v := range frames {
		for ; time.Duration(ai)*time.Second*1024/48000 <= v.Time; ai++ {
			pkts = append(pkts, av.Packet{Idx: 1, Data: []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}, Time: time.Duration(ai) * time.Second * 1024 / 48000})
		}
		pkts = append(pkts, v)
	}
	_, _, file := muxH265(t, codecs, pkts)
	out := probe(t, file, "v", "stream=codec_name,codec_tag_string,profile,width,height,nb_read_packets")
	if !strings.HasPrefix(out, "hevc,Main,hvc1,160,96,") {
		t.Fatalf("ffprobe %q", out)
	}
	path := t.TempDir() + "/out.mp4"
	os.WriteFile(path, file, 0o644)
	times, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "packet=dts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range strings.Fields(string(times)) {
		if v, _ := strconv.ParseFloat(s, 64); int(v*1000+0.5) != i*40 {
			t.Fatalf("frame %d at %s s", i, s)
		}
	}
	msg, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v", "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(msg)) > 0 {
		t.Fatalf("decode: %v\n%s", err, msg)
	}
}

func muxH265(t *testing.T, codecs []av.CodecData, pkts []av.Packet) (string, []byte, []byte) {
	t.Helper()
	m := NewMuxer(nil)
	m.WriteHeader(codecs)
	meta, init, err := m.InitSegment(codecs)
	if err != nil {
		t.Fatal(err)
	}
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

// TestH265InBandParameterSets: a decoder configuration record without
// array_completeness (as hev1 files have) is rebuilt for hvc1, and
// parameter sets in the samples that repeat those of the record are
// dropped, other NAL units kept.
func TestH265InBandParameterSets(t *testing.T) {
	cd, frames := h265Clip(t)
	rec := bytes.Clone(cd.AVCDecoderConfRecordBytes())
	for n, i := 23, 0; i < int(rec[22]); i++ { // clear array_completeness
		rec[n] &^= 0x80
		count := int(binary.BigEndian.Uint16(rec[n+1:]))
		n += 3
		for j := 0; j < count; j++ {
			n += 2 + int(binary.BigEndian.Uint16(rec[n:]))
		}
	}
	hev1, err := h265parser.NewCodecDataFromAVCDecoderConfRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	ri := cd.RecordInfo
	otherSPS := append(bytes.Clone(ri.SPS[0]), 0x80)
	key := frames[0]
	key.Data = append(avcc(ri.VPS[0], ri.SPS[0], ri.PPS[0], otherSPS), key.Data...)
	m := NewMuxer(nil)
	m.SetMaxFrames(0)
	m.WriteHeader([]av.CodecData{hev1})
	_, init, err := m.InitSegment([]av.CodecData{hev1})
	if err != nil {
		t.Fatal(err)
	}
	if conf := initTracks(t, init)[0].Media.Info.Sample.SampleDesc.HV1Desc.Conf.Data; !bytes.Equal(conf, cd.AVCDecoderConfRecordBytes()) {
		t.Fatalf("hvcC %x\nwant %x", conf, cd.AVCDecoderConfRecordBytes())
	}
	m.WritePacket(key, false)
	got, frag, _ := m.WritePacket(frames[1], false)
	if !got {
		t.Fatal("no fragment")
	}
	mdat := frag[bytes.Index(frag, []byte("mdat"))+4:]
	if want := append(avcc(otherSPS), frames[0].Data...); !bytes.Equal(mdat, want) {
		t.Fatalf("sample %x\nwant %x", mdat, want)
	}
}
