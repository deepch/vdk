package dvrip

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mkv"
)

type recCodec struct {
	name     string
	media    byte
	typ      av.CodecType
	params   [][]byte
	key, ref []byte
}

var recCodecs = []recCodec{
	{"h264", mediaH264, av.H264, [][]byte{testSPS, testPPS}, []byte{0x65, 0x88, 1, 2}, []byte{0x41, 0x9a, 3}},
	{"h265", mediaH265, av.H265, [][]byte{h265VPS, h265SPS, h265PPS}, []byte{0x26, 0x01, 0xaf, 1, 2}, []byte{0x02, 0x01, 0xd0, 3}},
}

// recMedia is I A P A P I A at 25 fps with 40ms of G.711 per audio frame.
func (rc recCodec) stream() []byte {
	key := iFrame(rc.media, 25, annexB(append(append([][]byte{}, rc.params...), rc.key)...))
	ref := pFrame(annexB(rc.ref))
	audio := audioFrame(mediaG711A, bytes.Repeat([]byte{0xd5}, 320))
	var b []byte
	for _, f := range [][]byte{key, audio, ref, audio, ref, key, audio} {
		b = append(b, f...)
	}
	return b
}

type wantPkt struct {
	key  bool
	ms   int
	data []byte
}

func (rc recCodec) want() (video, audio []wantPkt) {
	k, r, a := avcc(rc.key), avcc(rc.ref), bytes.Repeat([]byte{0xd5}, 320)
	video = []wantPkt{{true, 0, k}, {false, 40, r}, {false, 80, r}, {true, 120, k}}
	audio = []wantPkt{{true, 40, a}, {true, 80, a}, {true, 120, a}}
	return
}

// demuxMKV reads a whole Matroska stream with mkv.NewDemuxer.
func demuxMKV(t *testing.T, r io.Reader) (streams []av.CodecData, video, audio []av.Packet) {
	t.Helper()
	dmx := mkv.NewDemuxer(r)
	streams, err := dmx.Streams()
	if err != nil {
		t.Fatalf("mkv streams: %v", err)
	}
	for {
		pkt, err := dmx.ReadPacket()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("mkv packet: %v", err)
		}
		if pkt.Idx == videoIdx {
			video = append(video, pkt)
		} else {
			audio = append(audio, pkt)
		}
	}
}

func checkPackets(t *testing.T, kind string, got []av.Packet, want []wantPkt) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d packets, want %d", kind, len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Time != time.Duration(w.ms)*time.Millisecond || (kind == "video" && g.IsKeyFrame != w.key) || !bytes.Equal(g.Data, w.data) {
			t.Errorf("%s %d: time %v key %v data %x, want %dms key %v data %x", kind, i, g.Time, g.IsKeyFrame, g.Data, w.ms, w.key, w.data)
		}
	}
}

// TestRecordMKV runs a fake device through the dvrip client and Record
// into a file and into a live pipe, then reads it back with mkv.
func TestRecordMKV(t *testing.T) {
	for _, rc := range recCodecs {
		for _, mode := range []string{"file", "live"} {
			t.Run(rc.name+"/"+mode, func(t *testing.T) {
				dev := newDevice(t, rc.stream())
				dev.closeAfterMedia = true
				go dev.serve()
				c, err := Dial(dev.url("/Main"))
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()

				var r io.Reader
				if mode == "file" {
					f, err := os.Create(filepath.Join(t.TempDir(), "rec.mkv"))
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
					if err := c.Record(context.Background(), f); err != nil {
						t.Fatalf("record: %v", err)
					}
					if _, err := f.Seek(0, io.SeekStart); err != nil {
						t.Fatal(err)
					}
					r = f
				} else {
					pr, pw := io.Pipe()
					go func() { pw.CloseWithError(c.Record(context.Background(), pw)) }()
					r = pr
				}

				streams, video, audio := demuxMKV(t, r)
				src, _ := c.Streams()
				if len(streams) != 2 || streams[0].Type() != rc.typ || streams[1].Type() != av.PCM_ALAW {
					t.Fatalf("streams = %v", streams)
				}
				sv, gv := src[0].(av.VideoCodecData), streams[0].(av.VideoCodecData)
				if sv.Width() != gv.Width() || sv.Height() != gv.Height() {
					t.Errorf("size %dx%d, want %dx%d", gv.Width(), gv.Height(), sv.Width(), sv.Height())
				}
				wv, wa := rc.want()
				checkPackets(t, "video", video, wv)
				checkPackets(t, "audio", audio, wa)
			})
		}
	}
}

// A codec change ends the recording; the next one starts with the new
// key frame.
func TestRecordCodecChange(t *testing.T) {
	dev := newDevice(t, testMedia())
	dev.closeAfterMedia = true
	go dev.serve()
	c, err := Dial(dev.url("/Main"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var first, second bytes.Buffer
	if err := c.Record(context.Background(), &first); err != ErrCodecDataChange {
		t.Fatalf("first record: %v, want ErrCodecDataChange", err)
	}
	if err := c.Record(context.Background(), &second); err != nil {
		t.Fatalf("second record: %v", err)
	}

	s1, v1, _ := demuxMKV(t, &first)
	if s1[0].(av.VideoCodecData).Width() != 640 || len(v1) != 2 {
		t.Errorf("first: width %d, %d video packets", s1[0].(av.VideoCodecData).Width(), len(v1))
	}
	s2, v2, _ := demuxMKV(t, &second)
	if s2[0].(av.VideoCodecData).Width() != 1280 || len(v2) != 1 || !v2[0].IsKeyFrame || v2[0].Time != 0 {
		t.Errorf("second: width %d, packets %+v", s2[0].(av.VideoCodecData).Width(), v2)
	}
}

// Cancelling ctx stops a recording blocked on the device and still
// leaves a readable stream.
func TestRecordCancel(t *testing.T) {
	dev := newDevice(t, recCodecs[0].stream()) // keeps the connection open
	go dev.serve()
	c, err := Dial(dev.url("/Main"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	start := time.Now()
	if err := c.Record(ctx, &out); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("record: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("cancel took %v", d)
	}
	_, video, audio := demuxMKV(t, &out)
	if len(video) != 4 || len(audio) != 3 {
		t.Errorf("%d video, %d audio packets", len(video), len(audio))
	}
}
