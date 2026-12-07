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
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/format/flv/flvio"
)

// g711Clip is the H.264 test clip with its AAC track replaced by 20 ms
// G.711 packets (160 bytes each) over the same time span.
func g711Clip(t *testing.T, typ av.CodecType) ([]av.CodecData, []av.Packet) {
	t.Helper()
	codecs, pkts := clip(t, "../hls/testdata/test.h264", false)
	var video []av.Packet
	for _, p := range pkts {
		if p.Idx == 0 {
			video = append(video, p)
		}
	}
	end := video[len(video)-1].Time
	var audio []av.Packet
	for tm := time.Duration(0); tm <= end; tm += 20 * time.Millisecond {
		b := make([]byte, 160)
		for i := range b {
			b[i] = byte(len(audio)*7 + i) // anything decodes
		}
		audio = append(audio, av.Packet{Idx: 1, Data: b, Time: tm})
	}
	acd := codec.NewPCMAlawCodecData()
	if typ == av.PCM_MULAW {
		acd = codec.NewPCMMulawCodecData()
	}
	pkts = pkts[:0]
	for len(video) > 0 || len(audio) > 0 {
		if len(audio) > 0 && (len(video) == 0 || audio[0].Time < video[0].Time) {
			pkts, audio = append(pkts, audio[0]), audio[1:]
		} else {
			pkts, video = append(pkts, video[0]), video[1:]
		}
	}
	return []av.CodecData{codecs[0], acd}, pkts
}

func audioPackets(pkts []av.Packet, idx int8) (out []av.Packet) {
	for _, p := range pkts {
		if p.Idx == idx {
			out = append(out, p)
		}
	}
	return out
}

func TestG711RoundTrip(t *testing.T) {
	for _, typ := range []av.CodecType{av.PCM_ALAW, av.PCM_MULAW} {
		t.Run(typ.String(), func(t *testing.T) {
			codecs, pkts := g711Clip(t, typ)
			data := mux(t, codecs, pkts)
			d := NewDemuxer(bytes.NewReader(data))
			got, err := d.Streams()
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].Type() != av.H264 || got[1].Type() != typ {
				t.Fatalf("streams %v", got)
			}
			if a := got[1].(av.AudioCodecData); a.SampleRate() != 8000 || a.ChannelLayout().Count() != 1 {
				t.Fatalf("audio %d Hz %d ch", a.SampleRate(), a.ChannelLayout().Count())
			}
			var read []av.Packet
			for {
				p, err := d.ReadPacket()
				if err != nil {
					break
				}
				read = append(read, p)
			}
			want, have := audioPackets(pkts, 1), audioPackets(read, 1)
			if len(have) != len(want) {
				t.Fatalf("%d audio packets, want %d", len(have), len(want))
			}
			for i := range want {
				if !bytes.Equal(have[i].Data, want[i].Data) || have[i].Time != want[i].Time {
					t.Fatalf("audio packet %d: %v %d bytes, want %v %d bytes", i, have[i].Time, len(have[i].Data), want[i].Time, len(want[i].Data))
				}
			}
			if n := len(audioPackets(read, 0)); n != videoFrames(pkts) {
				t.Fatalf("%d video frames, want %d", n, videoFrames(pkts))
			}
		})
	}
}

// TestG711Header checks the audio tag byte against what ffmpeg writes:
// codec 7/8, rate bits 0, 16-bit, mono.
func TestG711Header(t *testing.T) {
	for typ, want := range map[av.CodecType]byte{av.PCM_ALAW: 0x72, av.PCM_MULAW: 0x82} {
		cd := codec.NewPCMAlawCodecData()
		if typ == av.PCM_MULAW {
			cd = codec.NewPCMMulawCodecData()
		}
		if _, ok, err := CodecDataToTag(cd); ok || err != nil {
			t.Fatalf("%v: CodecDataToTag ok=%v err=%v, want no sequence header", typ, ok, err)
		}
		tag, _ := PacketToTag(av.Packet{Idx: 1, Data: []byte{1, 2}}, cd)
		b := make([]byte, flvio.MaxTagSubHeaderLength)
		if n := tag.FillHeader(b); n != 1 || b[0] != want {
			t.Errorf("%v: header % x, want %02x", typ, b[:n], want)
		}
		md, err := NewMetadataByStreams([]av.CodecData{cd})
		if err != nil || md["audiocodecid"] != int(want>>4) {
			t.Errorf("%v: metadata %v %v", typ, md, err)
		}
	}
}

// TestG711FFprobe checks that ffmpeg reads and decodes the G.711 track.
func TestG711FFprobe(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for typ, name := range map[av.CodecType]string{av.PCM_ALAW: "pcm_alaw", av.PCM_MULAW: "pcm_mulaw"} {
		codecs, pkts := g711Clip(t, typ)
		path := filepath.Join(t.TempDir(), "out.flv")
		if err := os.WriteFile(path, mux(t, codecs, pkts), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("ffprobe", "-v", "error", "-count_packets", "-select_streams", "a",
			"-show_entries", "stream=codec_name,sample_rate,channels,nb_read_packets", "-of", "csv=p=0", path).Output()
		if err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
		want := fmt.Sprintf("%s,8000,1,%d", name, len(audioPackets(pkts, 1)))
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("ffprobe: %q, want %q", got, want)
		}
		dec, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:a", "-f", "null", "-").CombinedOutput()
		if err != nil || len(bytes.TrimSpace(dec)) > 0 {
			t.Errorf("%s decode: %v\n%s", name, err, dec)
		}
	}
}
