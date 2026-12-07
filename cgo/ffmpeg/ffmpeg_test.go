package ffmpeg

import (
	"encoding/binary"
	"image"
	"math"
	"os"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

func TestMain(m *testing.M) {
	SetLogLevel(ERROR)
	os.Exit(m.Run())
}

// h264Clip reads testdata/test.h264 (160x96, 50 frames, Annex B with an
// AUD per frame) as AVCC access units.
func h264Clip(t *testing.T) (h264parser.CodecData, [][]byte, []bool) {
	t.Helper()
	raw, err := os.ReadFile("testdata/test.h264")
	if err != nil {
		t.Fatal(err)
	}
	var sps, pps []byte
	var aus [][]byte
	var keys []bool
	nalus, _ := h264parser.SplitNALUs(raw)
	for _, n := range nalus {
		switch typ := n[0] & 0x1f; typ {
		case 9:
			aus = append(aus, nil)
			keys = append(keys, false)
		case 7:
			sps = n
		case 8:
			pps = n
		case 1, 5:
			i := len(aus) - 1
			aus[i] = binary.BigEndian.AppendUint32(aus[i], uint32(len(n)))
			aus[i] = append(aus[i], n...)
			keys[i] = keys[i] || typ == 5
		}
	}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd, aus, keys
}

func TestVersion(t *testing.T) {
	t.Logf("libavcodec %s", Version())
	if !HasDecoder("h264") || !HasEncoder("aac") {
		t.Fatal("no h264 decoder or aac encoder")
	}
	if HasDecoder("no-such-decoder") {
		t.Fatal("HasDecoder: unknown name found")
	}
}

func checkPicture(t *testing.T, img *VideoFrame) {
	t.Helper()
	if img.Image.Rect != image.Rect(0, 0, 160, 96) || img.Image.SubsampleRatio != image.YCbCrSubsampleRatio420 {
		t.Fatalf("picture %v %v", img.Image.Rect, img.Image.SubsampleRatio)
	}
	// Every pixel must be readable: the planes cover the whole picture.
	var sum int
	for y := 0; y < 96; y++ {
		for x := 0; x < 160; x++ {
			c := img.Image.YCbCrAt(x, y)
			sum += int(c.Y)
		}
	}
	if sum == 0 {
		t.Fatal("black picture")
	}
}

func TestVideoDecode(t *testing.T) {
	cd, aus, _ := h264Clip(t)
	if len(aus) != 50 {
		t.Fatalf("%d access units", len(aus))
	}
	dec, err := NewVideoDecoder(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	pictures := 0
	for _, au := range aus {
		img, err := dec.Decode(au)
		if err != nil {
			t.Fatal(err)
		}
		if img == nil {
			continue
		}
		checkPicture(t, img)
		img.Free()
		img.Free() // twice is harmless
		pictures++
	}
	if pictures != 50 {
		t.Fatalf("%d pictures, want 50", pictures)
	}
	if img, err := dec.Decode(nil); img != nil || err != nil {
		t.Fatalf("empty packet: %v %v", img, err)
	}
}

// DecodeSingle gives the picture of every key frame at once, and the
// decoder stays usable after it drains.
func TestVideoDecodeSingle(t *testing.T) {
	cd, aus, keys := h264Clip(t)
	dec, err := NewVideoDecoder(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	n := 0
	for i, au := range aus {
		if !keys[i] {
			continue
		}
		img, err := dec.DecodeSingle(au)
		if err != nil {
			t.Fatal(err)
		}
		if img == nil {
			t.Fatalf("key frame %d: no picture", i)
		}
		checkPicture(t, img)
		n++
	}
	if n != 5 {
		t.Fatalf("%d key frames, want 5", n)
	}
}

func TestVideoDecodeErrors(t *testing.T) {
	if _, err := NewVideoDecoder(codec.NewPCMAlawCodecData()); err == nil {
		t.Fatal("A-law accepted as video")
	}
}

func aacClip(t *testing.T) (aacparser.CodecData, [][]byte) {
	t.Helper()
	raw, err := os.ReadFile("testdata/test.aac")
	if err != nil {
		t.Fatal(err)
	}
	var cd aacparser.CodecData
	var pkts [][]byte
	for len(raw) > 0 {
		cfg, hdr, flen, _, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if cd.ConfigBytes == nil {
			if cd, err = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg); err != nil {
				t.Fatal(err)
			}
		}
		pkts = append(pkts, raw[hdr:flen])
		raw = raw[flen:]
	}
	return cd, pkts
}

func TestAudioDecodeAAC(t *testing.T) {
	cd, pkts := aacClip(t)
	dec, err := NewAudioDecoder(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	samples := 0
	for _, pkt := range pkts {
		ok, frame, err := dec.Decode(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		if frame.SampleFormat != av.FLTP || frame.ChannelLayout != av.CH_MONO || frame.SampleRate != 48000 {
			t.Fatalf("frame %v %v %d", frame.SampleFormat, frame.ChannelLayout, frame.SampleRate)
		}
		if len(frame.Data) != 1 || len(frame.Data[0]) != frame.SampleCount*4 {
			t.Fatalf("%d samples in %d planes of %d bytes", frame.SampleCount, len(frame.Data), len(frame.Data[0]))
		}
		samples += frame.SampleCount
	}
	if want := 1024 * len(pkts); samples < want-2048 || samples > want {
		t.Fatalf("%d samples from %d packets", samples, len(pkts))
	}
}

// alaw encodes linear PCM to G.711 A-law.
func alaw(s int16) byte {
	mask := byte(0xd5)
	v := int(s)
	if v < 0 {
		mask = 0x55
		v = -v - 1
	}
	seg := 0
	for v >= 256<<seg && seg < 7 {
		seg++
	}
	var b byte
	if seg == 0 {
		b = byte(v>>4) & 0x0f
	} else {
		b = byte(seg<<4) | byte(v>>(seg+3))&0x0f
	}
	return b ^ mask
}

func sine(n, rate int, freq, amp float64, at int) []int16 {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(at+i)/float64(rate)))
	}
	return s
}

func TestAudioDecodeALaw(t *testing.T) {
	dec, err := NewAudioDecoder(codec.NewPCMAlawCodecData())
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	pcm := sine(160, 8000, 1000, 8000, 0)
	pkt := make([]byte, len(pcm))
	for i, s := range pcm {
		pkt[i] = alaw(s)
	}
	ok, frame, err := dec.Decode(pkt)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if frame.SampleFormat != av.S16 || frame.ChannelLayout != av.CH_MONO || frame.SampleRate != 8000 || frame.SampleCount != 160 {
		t.Fatalf("frame %v %v %d %d", frame.SampleFormat, frame.ChannelLayout, frame.SampleRate, frame.SampleCount)
	}
	for i, want := range pcm {
		got := int16(binary.LittleEndian.Uint16(frame.Data[0][2*i:]))
		if d := int(got) - int(want); d < -300 || d > 300 {
			t.Fatalf("sample %d: %d, want %d", i, got, want)
		}
	}
}

func s16Frame(pcm []int16, rate int) av.AudioFrame {
	b := make([]byte, 2*len(pcm))
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(s))
	}
	return av.AudioFrame{SampleFormat: av.S16, ChannelLayout: av.CH_MONO, SampleRate: rate, SampleCount: len(pcm), Data: [][]byte{b}}
}

// The packed stereo output of the resampler has one plane, and the
// samples buffered for a format that changes come out first.
func TestResampler(t *testing.T) {
	r := &Resampler{OutSampleFormat: av.S16, OutChannelLayout: av.CH_STEREO, OutSampleRate: 16000}
	defer r.Close()
	total := 0
	for i := 0; i < 50; i++ {
		out, err := r.Resample(s16Frame(sine(160, 8000, 440, 10000, i*160), 8000))
		if err != nil {
			t.Fatal(err)
		}
		if out.SampleFormat != av.S16 || out.ChannelLayout != av.CH_STEREO || out.SampleRate != 16000 {
			t.Fatalf("out %v %v %d", out.SampleFormat, out.ChannelLayout, out.SampleRate)
		}
		if out.SampleCount > 0 && (len(out.Data) != 1 || len(out.Data[0]) != out.SampleCount*4) {
			t.Fatalf("%d samples in %d planes of %d bytes", out.SampleCount, len(out.Data), len(out.Data[0]))
		}
		total += out.SampleCount
	}
	// 1 s at 8 kHz is 16000 samples at 16 kHz, less the filter delay.
	if total < 15800 || total > 16000 {
		t.Fatalf("%d samples", total)
	}

	// FLTP stereo at 48 kHz: the 8 kHz tail is flushed into this frame.
	in := av.AudioFrame{SampleFormat: av.FLTP, ChannelLayout: av.CH_STEREO, SampleRate: 48000, SampleCount: 960,
		Data: [][]byte{make([]byte, 960*4), make([]byte, 960*4)}}
	out, err := r.Resample(in)
	if err != nil {
		t.Fatal(err)
	}
	if total+out.SampleCount < 16000+300 {
		t.Fatalf("after format change %d samples, total %d", out.SampleCount, total+out.SampleCount)
	}

	if _, err := r.Resample(av.AudioFrame{SampleFormat: av.FLTP, ChannelLayout: av.CH_STEREO, SampleRate: 48000, SampleCount: 960,
		Data: [][]byte{make([]byte, 960*4)}}); err == nil {
		t.Fatal("one plane for planar stereo accepted")
	}
}

// G.711-sized S16 frames at 8 kHz go through the AAC encoder at 16 kHz
// (resampled to its FLTP) and decode back to a sine of the same level.
func TestAudioEncodeAAC(t *testing.T) {
	enc, err := NewAudioEncoderByCodecType(av.AAC)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	enc.SetSampleRate(16000)
	enc.SetChannelLayout(av.CH_MONO)
	enc.SetBitrate(32000)
	if err := enc.SetOption("profile", "no-such-profile"); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if err := enc.SetOption("profile", "LC"); err != nil {
		t.Fatal(err)
	}
	if err := enc.SetOption("aac_coder", "fast"); err != nil {
		t.Fatal(err)
	}
	var coder string
	if err := enc.GetOption("aac_coder", &coder); err != nil || coder != "fast" {
		t.Fatalf("GetOption: %q %v", coder, err)
	}
	cd, err := enc.CodecData()
	if err != nil {
		t.Fatal(err)
	}
	if cd.Type() != av.AAC || cd.SampleRate() != 16000 || cd.ChannelLayout() != av.CH_MONO {
		t.Fatalf("codec data %v %d %v", cd.Type(), cd.SampleRate(), cd.ChannelLayout())
	}
	if enc.FrameSampleCount != 1024 || enc.SampleFormat != av.FLTP {
		t.Fatalf("encoder frame %d %v", enc.FrameSampleCount, enc.SampleFormat)
	}

	var pkts [][]byte
	for i := 0; i < 100; i++ { // 2 s
		p, err := enc.Encode(s16Frame(sine(160, 8000, 440, 10000, i*160), 8000))
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p...)
	}
	// 32000 samples at 16 kHz are 31 frames of 1024, less the delay.
	if len(pkts) < 25 || len(pkts) > 31 {
		t.Fatalf("%d packets", len(pkts))
	}

	dec, err := NewAudioDecoder(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var sum float64
	n := 0
	for _, pkt := range pkts[5:] { // past the encoder delay
		ok, frame, err := dec.Decode(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		for i := 0; i < frame.SampleCount; i++ {
			v := math.Float32frombits(binary.LittleEndian.Uint32(frame.Data[0][4*i:]))
			sum += float64(v) * float64(v)
			n++
		}
	}
	// The RMS of a sine of amplitude 10000/32768 is 0.216.
	if rms := math.Sqrt(sum / float64(n)); rms < 0.17 || rms > 0.26 {
		t.Fatalf("decoded RMS %.3f over %d samples", rms, n)
	}
}

func TestAudioEncoderByName(t *testing.T) {
	if _, err := NewAudioEncoderByName("no-such-encoder"); err == nil {
		t.Fatal("unknown encoder found")
	}
	enc, err := NewAudioEncoderByName("pcm_alaw")
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	enc.SetSampleRate(8000)
	enc.SetChannelLayout(av.CH_MONO)
	pkts, err := enc.Encode(s16Frame(sine(160, 8000, 1000, 8000, 0), 8000))
	if err != nil {
		t.Fatal(err)
	}
	if len(pkts) != 1 || len(pkts[0]) != 160 {
		t.Fatalf("%d packets", len(pkts))
	}
	pcm := sine(160, 8000, 1000, 8000, 0)
	for i, b := range pkts[0] {
		if want := alaw(pcm[i]); b != want {
			t.Fatalf("byte %d: %#x, want %#x", i, b, want)
		}
	}
}

// MP2 takes packed stereo S16 in frames of 1152 samples: the encoder
// buffer slices 4 bytes per sample.
func TestAudioEncodePackedStereo(t *testing.T) {
	if !HasEncoder("mp2") || !HasDecoder("mp2") {
		t.Skip("no mp2")
	}
	enc, err := NewAudioEncoderByName("mp2")
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	enc.SetSampleRate(48000)
	enc.SetChannelLayout(av.CH_STEREO)
	enc.SetSampleFormat(av.S16)
	enc.SetBitrate(192000)
	cd, err := enc.CodecData()
	if err != nil {
		t.Fatal(err)
	}
	if enc.FrameSampleCount != 1152 {
		t.Fatalf("frame size %d", enc.FrameSampleCount)
	}
	var pkts [][]byte
	for i := 0; i < 100; i++ { // 1 s in 10 ms frames
		left := sine(480, 48000, 440, 10000, i*480)
		b := make([]byte, 4*480)
		for j, s := range left {
			binary.LittleEndian.PutUint16(b[4*j:], uint16(s))
			binary.LittleEndian.PutUint16(b[4*j+2:], uint16(-s))
		}
		p, err := enc.Encode(av.AudioFrame{SampleFormat: av.S16, ChannelLayout: av.CH_STEREO, SampleRate: 48000, SampleCount: 480, Data: [][]byte{b}})
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p...)
	}
	if len(pkts) < 38 || len(pkts) > 41 {
		t.Fatalf("%d packets", len(pkts))
	}
	dec, err := NewAudioDecoder(cd)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var sum, corr float64
	n := 0
	for _, pkt := range pkts[3:] {
		ok, frame, err := dec.Decode(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		if frame.ChannelLayout != av.CH_STEREO {
			t.Fatalf("layout %v", frame.ChannelLayout)
		}
		l, r := frame.Data[0], frame.Data[1%len(frame.Data)]
		for i := 0; i < frame.SampleCount; i++ {
			var a, b float64
			if frame.SampleFormat == av.S16P {
				a, b = float64(int16(binary.LittleEndian.Uint16(l[2*i:]))), float64(int16(binary.LittleEndian.Uint16(r[2*i:])))
			} else {
				a, b = float64(int16(binary.LittleEndian.Uint16(l[4*i:]))), float64(int16(binary.LittleEndian.Uint16(l[4*i+2:])))
			}
			sum += a * a
			corr += a * b
			n++
		}
	}
	// Left is the sine, right its inverse.
	if rms := math.Sqrt(sum / float64(n)); rms < 6000 || rms > 8500 || corr > -0.8*sum {
		t.Fatalf("decoded RMS %.0f, correlation %.2f", rms, corr/sum)
	}
}
