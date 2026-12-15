package mp4

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/codec/opusparser"
	"github.com/deepch/vdk/format/fmp4/fmp4io"
	"github.com/deepch/vdk/format/mp4/mp4io"
	"github.com/deepch/vdk/utils/bits/pio"
)

func TestCodecDataFromTrack(t *testing.T) {
	t.Parallel()

	h264cd := h264CodecData(t)
	h264rec := h264cd.AVCDecoderConfRecordBytes()
	h265cd := h265CodecData(t)
	h265rec := h265cd.AVCDecoderConfRecordBytes()
	aaccd := aacCodecData(t)

	t.Run("avc1", func(t *testing.T) {
		trak := videoTrack(&mp4io.AVC1Desc{Conf: &mp4io.AVC1Conf{Data: h264rec}}, nil)
		got := mustCodec(t, trak)
		if got.Type() != av.H264 {
			t.Fatalf("type = %s, want H264", got.Type())
		}
		rec := got.(h264parser.CodecData).AVCDecoderConfRecordBytes()
		if !bytes.Equal(rec, h264rec) {
			t.Fatal("avcC bytes were not returned")
		}
	})

	for _, format := range []mp4io.Tag{0, mp4io.HEV1, mp4io.HEV1InBand} {
		format := format
		name := "hvc1"
		if format == mp4io.HEV1InBand {
			name = "hev1"
		}
		t.Run(name, func(t *testing.T) {
			trak := videoTrack(nil, &mp4io.HV1Desc{
				Format: format,
				Conf:   &mp4io.HV1Conf{Data: h265rec},
			})
			got := mustCodec(t, trak)
			if got.Type() != av.H265 {
				t.Fatalf("type = %s, want H265", got.Type())
			}
			rec := got.(h265parser.CodecData).AVCDecoderConfRecordBytes()
			if !bytes.Equal(rec, h265rec) {
				t.Fatal("hvcC bytes were not returned")
			}
		})
	}

	t.Run("mp4a", func(t *testing.T) {
		trak := &mp4io.Track{
			Media: &mp4io.Media{
				Info: &mp4io.MediaInfo{
					Sample: &mp4io.SampleTable{
						SampleDesc: &mp4io.SampleDesc{
							MP4ADesc: &mp4io.MP4ADesc{
								Conf: &mp4io.ElemStreamDesc{DecConfig: aaccd.MPEG4AudioConfigBytes()},
							},
						},
					},
				},
			},
		}
		got := mustCodec(t, trak)
		if got.Type() != av.AAC {
			t.Fatalf("type = %s, want AAC", got.Type())
		}
		if !bytes.Equal(got.(aacparser.CodecData).MPEG4AudioConfigBytes(), aaccd.MPEG4AudioConfigBytes()) {
			t.Fatal("AAC config bytes were not returned")
		}
	})

	t.Run("alaw", func(t *testing.T) {
		got := mustCodec(t, g711Track(mp4io.ALAW, 1, 8000, 0))
		if got.Type() != av.PCM_ALAW {
			t.Fatalf("type = %s, want PCM_ALAW", got.Type())
		}
	})
	t.Run("ulaw", func(t *testing.T) {
		got := mustCodec(t, g711Track(mp4io.ULAW, 1, 8000, 0))
		if got.Type() != av.PCM_MULAW {
			t.Fatalf("type = %s, want PCM_MULAW", got.Type())
		}
	})

	limits := []struct {
		name     string
		channels uint16
		rate     float64
		uniform  uint32
		missing  bool
	}{
		{name: "stereo", channels: 2, rate: 8000, uniform: 0},
		{name: "16 kHz", channels: 1, rate: 16000, uniform: 0},
		{name: "uniform stsz", channels: 1, rate: 8000, uniform: 1},
		{name: "missing stsz", channels: 1, rate: 8000, missing: true},
	}
	for _, tt := range limits {
		t.Run(tt.name, func(t *testing.T) {
			var sampleSize *mp4io.SampleSize
			if !tt.missing {
				sampleSize = &mp4io.SampleSize{SampleSize: tt.uniform}
			}
			trak := &mp4io.Track{
				Media: &mp4io.Media{
					Info: &mp4io.MediaInfo{
						Sample: &mp4io.SampleTable{
							SampleDesc: &mp4io.SampleDesc{
								G711Desc: &mp4io.G711Desc{
									Format:           mp4io.ALAW,
									NumberOfChannels: tt.channels,
									SampleRate:       tt.rate,
								},
							},
							SampleSize: sampleSize,
						},
					},
				},
			}
			_, err := CodecDataFromTrack(trak)
			if !errors.Is(err, ErrUnsupportedSample) {
				t.Fatalf("err = %v, want ErrUnsupportedSample", err)
			}
		})
	}

	t.Run("encv", func(t *testing.T) {
		assertTrackErr(t, unknownTrack("encv"), ErrEncrypted)
	})
	t.Run("enca", func(t *testing.T) {
		assertTrackErr(t, unknownTrack("enca"), ErrEncrypted)
	})
	for _, fourcc := range []string{"av01", "vp09", "ac-3"} {
		fourcc := fourcc
		t.Run(fourcc, func(t *testing.T) {
			// AV1, VP9, and AC-3 stay unread.
			data := []byte("dOps")
			assertTrackErr(t, unknownTrackData(fourcc, data), ErrUnsupportedSample)
		})
	}
	t.Run("opus without dOps", func(t *testing.T) {
		assertTrackErr(t, unknownTrackData("Opus", []byte("dOps")), ErrUnsupportedSample)
	})
	t.Run("avc3 without avcC", func(t *testing.T) {
		assertTrackErr(t, unknownTrack("avc3"), ErrInBandConfig)
	})
	t.Run("avc3 mdat is not a configuration", func(t *testing.T) {
		entry := visualSampleEntry("avc3", nil)
		mdat := make([]byte, 8+len(h264rec))
		pio.PutU32BE(mdat, uint32(len(mdat)))
		copy(mdat[4:8], "mdat")
		copy(mdat[8:], h264rec)
		entry = append(entry, mdat...)
		pio.PutU32BE(entry, uint32(len(entry)))
		assertTrackErr(t, unknownTrackData("avc3", entry), ErrInBandConfig)
	})
	t.Run("avc3", func(t *testing.T) {
		trak := unknownTrackData("avc3", visualSampleEntry("avc3", h264rec))
		got := mustCodec(t, trak)
		if got.Type() != av.H264 {
			t.Fatalf("type = %s, want H264", got.Type())
		}
		rec := got.(h264parser.CodecData).AVCDecoderConfRecordBytes()
		if !bytes.Equal(rec, h264rec) {
			t.Fatal("avc3 avcC bytes were not returned")
		}
	})
	t.Run("avc3 avcC after another box", func(t *testing.T) {
		entry := visualSampleEntry("avc3", nil)
		other := []byte{0, 0, 0, 8, 'p', 'a', 's', 'p'}
		avcc := append([]byte{0, 0, 0, 0, 'a', 'v', 'c', 'C'}, h264rec...)
		pio.PutU32BE(avcc, uint32(len(avcc)))
		entry = append(append(entry, other...), avcc...)
		pio.PutU32BE(entry, uint32(len(entry)))
		got := mustCodec(t, unknownTrackData("avc3", entry))
		rec := got.(h264parser.CodecData).AVCDecoderConfRecordBytes()
		if !bytes.Equal(rec, h264rec) {
			t.Fatal("avcC after another box was not returned")
		}
	})
	t.Run("avc3 empty avcC", func(t *testing.T) {
		_, avc1Err := CodecDataFromTrack(videoTrack(&mp4io.AVC1Desc{Conf: &mp4io.AVC1Conf{Data: []byte{0}}}, nil))
		_, avc3Err := CodecDataFromTrack(unknownTrackData("avc3", visualSampleEntry("avc3", []byte{0})))
		if avc1Err == nil || avc3Err == nil || avc1Err.Error() != avc3Err.Error() {
			t.Fatalf("avc1 err = %v, avc3 err = %v", avc1Err, avc3Err)
		}
		if errors.Is(avc3Err, ErrInBandConfig) {
			t.Fatal("empty avcC was reported as in-band configuration")
		}
	})
	for _, channels := range []int{1, 2} {
		channels := channels
		name := "opus mono"
		if channels == 2 {
			name = "opus stereo"
		}
		t.Run(name, func(t *testing.T) {
			got := mustCodec(t, opusTrack(channels))
			if got.Type() != av.OPUS {
				t.Fatalf("type = %s, want OPUS", got.Type())
			}
			cd := got.(*opusparser.CodecData)
			if cd.Channels != channels {
				t.Fatalf("channels = %d, want %d", cd.Channels, channels)
			}
			if cd.SampleRate() != 48000 {
				t.Fatalf("sample rate = %d, want 48000", cd.SampleRate())
			}
			wantLayout := av.CH_MONO
			if channels == 2 {
				wantLayout = av.CH_STEREO
			}
			if cd.ChannelLayout() != wantLayout {
				t.Fatalf("layout = %v, want %v", cd.ChannelLayout(), wantLayout)
			}
		})
	}
	t.Run("nil track", func(t *testing.T) {
		assertTrackErr(t, nil, ErrUnsupportedSample)
	})
	t.Run("no sample entry", func(t *testing.T) {
		trak := &mp4io.Track{Media: &mp4io.Media{Info: &mp4io.MediaInfo{Sample: &mp4io.SampleTable{
			SampleDesc: &mp4io.SampleDesc{},
		}}}}
		assertTrackErr(t, trak, ErrUnsupportedSample)
	})

	if ErrInBandConfig == nil || errors.Is(ErrInBandConfig, ErrEncrypted) || errors.Is(ErrInBandConfig, ErrUnsupportedSample) {
		t.Fatal("ErrInBandConfig is not a distinct sentinel")
	}
}

// TestStreamsOmitsHEVC fails if Demuxer.Streams publishes an hvc1 or hev1
// track. CodecDataFromTrack reads that same track.
func TestStreamsOmitsHEVC(t *testing.T) {
	t.Parallel()
	cd := h265CodecData(t)
	path := writeOneStream(t, cd)

	streams := demuxStreams(t, path)
	if len(streams) != 0 {
		t.Fatalf("Streams returned %d codecs, want none", len(streams))
	}
	got := mustCodec(t, firstTrack(t, path))
	if got.Type() != av.H265 {
		t.Fatalf("CodecDataFromTrack type = %s, want H265", got.Type())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(raw, []byte("hvc1"))
	if i < 0 {
		t.Fatal("muxed file has no hvc1 sample entry")
	}
	copy(raw[i:i+4], []byte("hev1"))
	hev := path + ".hev1.mp4"
	if err := os.WriteFile(hev, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if streams = demuxStreams(t, hev); len(streams) != 0 {
		t.Fatalf("Streams returned %d codecs for hev1, want none", len(streams))
	}
	trak := firstTrack(t, hev)
	if trak.Media.Info.Sample.SampleDesc.HV1Desc == nil ||
		trak.Media.Info.Sample.SampleDesc.HV1Desc.Format != mp4io.HEV1InBand {
		t.Fatal("hev1 sample entry was not stored on HV1Desc")
	}
	if len(trak.Media.Info.Sample.SampleDesc.Unknowns) != 0 {
		t.Fatal("hev1 sample entry stayed in Unknowns")
	}
	got = mustCodec(t, trak)
	if got.Type() != av.H265 {
		t.Fatalf("hev1 CodecDataFromTrack type = %s, want H265", got.Type())
	}
}

// TestStreamsOmitsAVC3 fails if Demuxer.Streams publishes an avc3 track.
// CodecDataFromTrack still reads an avcC inside that entry.
func TestStreamsOmitsAVC3(t *testing.T) {
	t.Parallel()
	cd := h264CodecData(t)
	path := writeOneStream(t, cd)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(raw, []byte("avc1"))
	if i < 0 {
		t.Fatal("muxed file has no avc1 sample entry")
	}
	copy(raw[i:i+4], []byte("avc3"))
	avc3 := path + ".avc3.mp4"
	if err := os.WriteFile(avc3, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if streams := demuxStreams(t, avc3); len(streams) != 0 {
		t.Fatalf("Streams returned %d codecs for avc3, want none", len(streams))
	}
	trak := firstTrack(t, avc3)
	if trak.Media.Info.Sample.SampleDesc.AVC1Desc != nil {
		t.Fatal("avc3 sample entry was stored on AVC1Desc")
	}
	if len(trak.Media.Info.Sample.SampleDesc.Unknowns) == 0 ||
		trak.Media.Info.Sample.SampleDesc.Unknowns[0].Tag() != mp4io.StringToTag("avc3") {
		t.Fatal("avc3 sample entry was not stored as an unknown")
	}
	got := mustCodec(t, trak)
	if got.Type() != av.H264 {
		t.Fatalf("avc3 CodecDataFromTrack type = %s, want H264", got.Type())
	}
	rec := got.(h264parser.CodecData).AVCDecoderConfRecordBytes()
	if !bytes.Equal(rec, cd.AVCDecoderConfRecordBytes()) {
		t.Fatal("avc3 file avcC bytes were not returned")
	}
}

func mustCodec(t *testing.T, trak *mp4io.Track) av.CodecData {
	t.Helper()
	got, err := CodecDataFromTrack(trak)
	if err != nil {
		t.Fatalf("CodecDataFromTrack: %v", err)
	}
	if got == nil {
		t.Fatal("CodecDataFromTrack returned a nil codec")
	}
	return got
}

func assertTrackErr(t *testing.T, trak *mp4io.Track, want error) {
	t.Helper()
	_, err := CodecDataFromTrack(trak)
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func videoTrack(avc *mp4io.AVC1Desc, hv1 *mp4io.HV1Desc) *mp4io.Track {
	return &mp4io.Track{
		Media: &mp4io.Media{
			Info: &mp4io.MediaInfo{
				Sample: &mp4io.SampleTable{
					SampleDesc: &mp4io.SampleDesc{AVC1Desc: avc, HV1Desc: hv1},
				},
			},
		},
	}
}

func g711Track(format mp4io.Tag, channels uint16, rate float64, uniform uint32) *mp4io.Track {
	return &mp4io.Track{
		Media: &mp4io.Media{
			Info: &mp4io.MediaInfo{
				Sample: &mp4io.SampleTable{
					SampleDesc: &mp4io.SampleDesc{
						G711Desc: &mp4io.G711Desc{
							Format:           format,
							NumberOfChannels: channels,
							SampleRate:       rate,
						},
					},
					SampleSize: &mp4io.SampleSize{SampleSize: uniform},
				},
			},
		},
	}
}

func unknownTrack(fourcc string) *mp4io.Track {
	return unknownTrackData(fourcc, []byte{0, 0, 0, 8, fourcc[0], fourcc[1], fourcc[2], fourcc[3]})
}

func visualSampleEntry(fourcc string, conf []byte) []byte {
	desc := &mp4io.AVC1Desc{
		DataRefIdx:           1,
		Width:                16,
		Height:               16,
		HorizontalResolution: 72,
		VorizontalResolution: 72,
		FrameCount:           1,
		Depth:                24,
		ColorTableId:         -1,
	}
	if conf != nil {
		desc.Conf = &mp4io.AVC1Conf{Data: conf}
	}
	buf := make([]byte, desc.Len())
	desc.Marshal(buf)
	copy(buf[4:8], fourcc)
	return buf
}

func opusTrack(channels int) *mp4io.Track {
	entry := fmp4io.OpusSampleEntry{
		DataRefIdx:       1,
		NumberOfChannels: uint16(channels),
		SampleSize:       16,
		SampleRate:       48000,
		Conf: &fmp4io.OpusSpecificConfiguration{
			OutputChannelCount: uint8(channels),
			PreSkip:            3840,
			InputSampleRate:    48000,
		},
	}
	buf := make([]byte, entry.Len())
	entry.Marshal(buf)
	return unknownTrackData("Opus", buf)
}

func unknownTrackData(fourcc string, data []byte) *mp4io.Track {
	return &mp4io.Track{
		Media: &mp4io.Media{
			Info: &mp4io.MediaInfo{
				Sample: &mp4io.SampleTable{
					SampleDesc: &mp4io.SampleDesc{
						Unknowns: []mp4io.Atom{&mp4io.Dummy{Tag_: mp4io.StringToTag(fourcc), Data: data}},
					},
				},
			},
		},
	}
}

func h264CodecData(t *testing.T) h264parser.CodecData {
	t.Helper()
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	pps := []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

func h265CodecData(t *testing.T) h265parser.CodecData {
	t.Helper()
	vps := mustHex(t, "40010c01ffff01600000030090000003000003005dba0240")
	sps := mustHex(t, "42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	pps := mustHex(t, "4401c172b44240")
	cd, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

func aacCodecData(t *testing.T) aacparser.CodecData {
	t.Helper()
	cd, err := aacparser.NewCodecDataFromMPEG4AudioConfigBytes([]byte{0x11, 0x90})
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeOneStream(t *testing.T, cd av.CodecData) string {
	t.Helper()
	path := t.TempDir() + "/one.mp4"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mux := NewMuxer(f)
	if err = mux.WriteHeader([]av.CodecData{cd}); err != nil {
		t.Fatal(err)
	}
	if err = mux.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	return path
}

func demuxStreams(t *testing.T, path string) []av.CodecData {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	streams, err := NewDemuxer(f).Streams()
	if err != nil {
		t.Fatalf("Streams: %v", err)
	}
	return streams
}

func firstTrack(t *testing.T, path string) *mp4io.Track {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	atoms, err := mp4io.ReadFileAtoms(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, atom := range atoms {
		moov, ok := atom.(*mp4io.Movie)
		if !ok || len(moov.Tracks) == 0 {
			continue
		}
		return moov.Tracks[0]
	}
	t.Fatal("file has no track")
	return nil
}
