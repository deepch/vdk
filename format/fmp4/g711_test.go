package fmp4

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
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/format/fmp4/fmp4io"
)

// g711Packets returns 20 ms packets (160 samples) covering d.
func g711Packets(d time.Duration) (pkts []av.Packet) {
	for tm := time.Duration(0); tm < d; tm += 20 * time.Millisecond {
		b := make([]byte, 160)
		for i := range b {
			b[i] = byte(len(pkts)*3 + i)
		}
		pkts = append(pkts, av.Packet{Idx: 1, Data: b, Time: tm})
	}
	return pkts
}

func g711Codec(typ av.CodecType) av.AudioCodecData {
	if typ == av.PCM_MULAW {
		return codec.NewPCMMulawCodecData()
	}
	return codec.NewPCMAlawCodecData()
}

// TestG711SampleEntry checks the 'alaw' / 'ulaw' entry and the timescale,
// and that the entry parses back.
func TestG711SampleEntry(t *testing.T) {
	for typ, tag := range map[av.CodecType]fmp4io.Tag{av.PCM_ALAW: fmp4io.ALAW, av.PCM_MULAW: fmp4io.ULAW} {
		f, err := NewTrack(g711Codec(typ))
		if err != nil {
			t.Fatal(err)
		}
		if f.TimeScale() != 8000 {
			t.Errorf("%v: timescale %d", typ, f.TimeScale())
		}
		_, _, init := f.MovieHeader()
		atoms, err := fmp4io.ReadFileAtoms(bytes.NewReader(init))
		if err != nil {
			t.Fatal(err)
		}
		var e *fmp4io.G711Desc
		for _, a := range atoms {
			if m, ok := a.(*fmp4io.Movie); ok && len(m.Tracks) == 1 {
				e = m.Tracks[0].Media.Info.Sample.SampleDesc.G711Desc
			}
		}
		if e == nil || e.Tag() != tag || e.NumberOfChannels != 1 || e.SampleRate != 8000 || e.SampleSize != 16 {
			t.Fatalf("%v: sample entry %+v", typ, e)
		}
	}
}

// TestMovieH265G711 writes H.265 + G.711 as fMP4 and, when ffmpeg is
// installed, checks that it reads the audio as pcm_alaw / pcm_mulaw with
// every sample and decodes the file.
func TestMovieH265G711(t *testing.T) {
	for typ, name := range map[av.CodecType]string{av.PCM_ALAW: "alaw", av.PCM_MULAW: "mulaw"} {
		t.Run(name, func(t *testing.T) {
			vcd, vpkts := loadH265(t)
			end := vpkts[len(vpkts)-1].Time
			apkts := g711Packets(end + 40*time.Millisecond)
			f, err := NewMovie([]av.CodecData{vcd, g711Codec(typ)})
			if err != nil {
				t.Fatal(err)
			}
			_, _, init := f.MovieHeader()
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
			// the fragmenter keeps the last packet of each track back
			// (its duration is not known yet): what it wrote is
			// everything but that one
			written := ai - 1
			frag, _ := f.Fragment()
			out.Write(frag.Bytes)

			for _, tool := range []string{"ffmpeg", "ffprobe"} {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skip("no " + tool)
				}
			}
			path := filepath.Join(t.TempDir(), "out.mp4")
			if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			probe, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-count_packets",
				"-show_entries", "stream=codec_name,codec_tag_string,sample_rate,channels,time_base,nb_read_packets",
				"-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatalf("ffprobe: %v\n%s", err, probe)
			}
			want := fmt.Sprintf("pcm_%s,%s,8000,1,1/8000,%d", name, map[string]string{"alaw": "alaw", "mulaw": "ulaw"}[name], written)
			if got := strings.TrimSpace(string(probe)); got != want {
				t.Fatalf("ffprobe %q, want %q", got, want)
			}
			// decoded samples: 160 per packet
			dec, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-show_entries",
				"frame=nb_samples", "-of", "csv=p=0", path).Output()
			if err != nil {
				t.Fatal(err)
			}
			samples := 0
			for _, l := range strings.Fields(string(dec)) {
				var n int
				fmt.Sscan(l, &n)
				samples += n
			}
			if samples != 160*written {
				t.Fatalf("%d decoded samples, want %d", samples, 160*written)
			}
			msg, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
			if err != nil || len(bytes.TrimSpace(msg)) > 0 {
				t.Fatalf("decode: %v\n%s", err, msg)
			}
		})
	}
}
