package mp4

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
	"github.com/deepch/vdk/codec/h264parser"
)

// h264Clip splits ../hls/testdata/test.h264 (Annex B, one AUD per frame,
// 25 fps) into codec data and AVCC frames.
func h264Clip(t *testing.T) (h264parser.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("../hls/testdata/test.h264")
	if err != nil {
		t.Fatal(err)
	}
	var sps, pps []byte
	var pkts []av.Packet
	var au []byte
	key := false
	flush := func() {
		if len(au) > 0 {
			pkts = append(pkts, av.Packet{IsKeyFrame: key, Data: au, Time: time.Duration(len(pkts)) * 40 * time.Millisecond})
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
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

// g711File writes H.264 + 20 ms G.711 packets into an .mp4 and returns
// its path and the audio packets.
func g711File(t *testing.T, typ av.CodecType) (string, []av.Packet) {
	t.Helper()
	vcd, video := h264Clip(t)
	acd := codec.NewPCMAlawCodecData()
	if typ == av.PCM_MULAW {
		acd = codec.NewPCMMulawCodecData()
	}
	end := video[len(video)-1].Time + 40*time.Millisecond
	var audio []av.Packet
	for tm := time.Duration(0); tm < end; tm += 20 * time.Millisecond {
		b := make([]byte, 160)
		for i := range b {
			b[i] = byte(len(audio)*5 + i)
		}
		audio = append(audio, av.Packet{Idx: 1, Data: b, Time: tm})
	}
	path := filepath.Join(t.TempDir(), "out.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m := NewMuxer(f)
	if err := m.WriteHeader([]av.CodecData{vcd, acd}); err != nil {
		t.Fatal(err)
	}
	vi, ai := 0, 0
	for vi < len(video) || ai < len(audio) {
		var p av.Packet
		if ai < len(audio) && (vi == len(video) || audio[ai].Time < video[vi].Time) {
			p, ai = audio[ai], ai+1
		} else {
			p, vi = video[vi], vi+1
		}
		if err := m.WritePacket(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	return path, audio
}

func TestG711RoundTrip(t *testing.T) {
	for _, typ := range []av.CodecType{av.PCM_ALAW, av.PCM_MULAW} {
		t.Run(typ.String(), func(t *testing.T) {
			path, audio := g711File(t, typ)
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			d := NewDemuxer(f)
			streams, err := d.Streams()
			if err != nil {
				t.Fatal(err)
			}
			if len(streams) != 2 || streams[0].Type() != av.H264 || streams[1].Type() != typ {
				t.Fatalf("streams %v", streams)
			}
			if ts := d.streams[1].timeScale; ts != 8000 {
				t.Fatalf("audio timescale %d, want 8000", ts)
			}
			var got []av.Packet
			for {
				p, err := d.ReadPacket()
				if err != nil {
					break
				}
				if p.Idx == 1 {
					got = append(got, p)
				}
			}
			if len(got) != len(audio) {
				t.Fatalf("%d audio packets, want %d", len(got), len(audio))
			}
			for i := range audio {
				if !bytes.Equal(got[i].Data, audio[i].Data) || got[i].Time != audio[i].Time {
					t.Fatalf("audio packet %d: %v, want %v", i, got[i].Time, audio[i].Time)
				}
			}
		})
	}
}

// TestG711FFprobe checks that ffmpeg reads the G.711 track with the right
// duration and decodes it.
func TestG711FFprobe(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for typ, want := range map[av.CodecType]string{av.PCM_ALAW: "pcm_alaw,alaw", av.PCM_MULAW: "pcm_mulaw,ulaw"} {
		path, audio := g711File(t, typ)
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a", "-count_packets", "-show_entries",
			"stream=codec_name,codec_tag_string,sample_rate,channels,duration_ts,nb_read_packets", "-of", "csv=p=0", path).Output()
		if err != nil {
			t.Fatalf("ffprobe: %v %s", err, out)
		}
		want = fmt.Sprintf("%s,8000,1,%d,%d", want, 160*len(audio), len(audio))
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("ffprobe %q, want %q", got, want)
		}
		msg, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
		if err != nil || len(bytes.TrimSpace(msg)) > 0 {
			t.Errorf("%v decode: %v\n%s", typ, err, msg)
		}
	}
}
