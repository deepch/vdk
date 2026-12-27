package ts

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/ts/tsio"
)

// An ffmpeg clip: libx265 160x120, 25 fps, 2 s, with AAC.
const h265Clip = "../srt/testdata/h265_aac.ts"

func TestDemuxH265(t *testing.T) {
	data, err := os.ReadFile(h265Clip)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDemuxer(bytes.NewReader(data))
	streams, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 2 || streams[0].Type() != av.H265 || streams[1].Type() != av.AAC {
		t.Fatalf("streams %v", streams)
	}
	if v := streams[0].(h265parser.CodecData); v.Width() != 160 || v.Height() != 120 {
		t.Fatalf("%dx%d", v.Width(), v.Height())
	}
	frames := 0
	for {
		pkt, err := d.ReadPacket()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if pkt.Idx != 0 {
			continue
		}
		frames++
		// One access unit, AVCC, VCL NAL units only.
		for b := pkt.Data; len(b) > 0; {
			n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
			if n == 0 || 4+n > len(b) {
				t.Fatalf("frame %d: bad NAL length %d", frames, n)
			}
			if typ := (b[4] >> 1) & 0x3f; typ >= 32 {
				t.Fatalf("frame %d: NAL type %d", frames, typ)
			}
			b = b[4+n:]
		}
	}
	if frames != 50 {
		t.Fatalf("%d frames, want 50", frames)
	}
}

// Feed with AnnexB and FedStreams, as format/srt uses them.
func TestFeedH265(t *testing.T) {
	data, err := os.ReadFile(h265Clip)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDemuxer(nil)
	d.AnnexB = true
	if _, _, ok := d.FedStreams(); ok {
		t.Fatal("streams before the PMT")
	}
	if err = d.Feed(data); err != nil {
		t.Fatal(err)
	}
	types, codecs, ok := d.FedStreams()
	if !ok || len(types) != 2 || types[0] != tsio.ElementaryStreamTypeH265 || types[1] != tsio.ElementaryStreamTypeAdtsAAC {
		t.Fatalf("types %v", types)
	}
	if codecs[0] == nil || codecs[0].Type() != av.H265 || codecs[1] == nil {
		t.Fatalf("codecs %v", codecs)
	}
	frames := 0
	for {
		pkt, typ, ok := d.Pop()
		if !ok {
			break
		}
		if typ == tsio.ElementaryStreamTypeH265 {
			frames++
			if !bytes.HasPrefix(pkt.Data[4:], []byte{0, 0, 0, 1}) {
				t.Fatalf("frame %d is not Annex B", frames)
			}
		}
	}
	// The last PES packet completes only when the next one starts.
	if frames != 49 {
		t.Fatalf("%d frames, want 49", frames)
	}
}
