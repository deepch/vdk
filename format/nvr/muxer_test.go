package nvr

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

const au = 1024 * time.Second / 48000

func aac(t *testing.T) av.CodecData {
	t.Helper()
	cd, err := aacparser.NewCodecDataFromMPEG4AudioConfigBytes([]byte{0x11, 0x90})
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

type event struct {
	open bool
	name string
	dur  time.Duration
}

func recorder(t *testing.T, format string, limit int, streams ...av.CodecData) (*Muxer, *[]event) {
	t.Helper()
	var events []event
	dir := t.TempDir()
	path := "{start_pts}-{end_pts}-{duration_millisecond}.mp4"
	if format == NVR {
		path = dir
	}
	m, err := NewMuxer("", "", "", "", "", []string{dir}, path, format, limit, func(open bool, _ string, name string, _ int64, _, _ time.Time, d time.Duration) {
		events = append(events, event{open, filepath.Base(name), d})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.WriteHeader(streams); err != nil {
		t.Fatal(err)
	}
	return m, &events
}

func packet(t *testing.T, m *Muxer, idx int8, ts, d time.Duration, key bool) {
	t.Helper()
	if err := m.WritePacket(av.Packet{Idx: idx, Time: ts, Duration: d, IsKeyFrame: key, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
}

func TestParallelAAC(t *testing.T) {
	for _, d := range []time.Duration{au, 0} {
		t.Run(d.String(), func(t *testing.T) {
			m, events := recorder(t, MP4, 1, aac(t), aac(t))
			for i := range 48 {
				for idx := range 2 {
					packet(t, m, int8(idx), 5*time.Second+time.Duration(i)*au, d, d != 0 && i == 0 && idx == 0)
				}
				if i == 46 && m.dur != 47*au {
					t.Errorf("47 pairs: got %v, want %v", m.dur, 47*au)
				}
			}
			if err := m.WriteTrailer(); err != nil {
				t.Fatal(err)
			}
			e := *events
			if len(e) != 4 || !e[0].open || e[0].dur != 0 ||
				e[1] != (event{false, "5000-5981-1002.mp4", 47 * au}) ||
				!e[2].open || e[2].dur != 0 || e[3] != (event{false, "6002-6002-21.mp4", au}) {
				t.Fatalf("events %+v", e)
			}
		})
	}
}

func h264(t *testing.T) av.CodecData {
	t.Helper()
	video, err := h264parser.NewCodecDataFromSPSAndPPS([]byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0, 0xa0, 0x3d, 0xa1, 0, 0, 3, 0, 1, 0, 0, 3, 0, 0x32, 0xf, 0x16, 0x2e, 0x48}, []byte{0x68, 0xcb, 0x83, 0xcb, 0x20})
	if err != nil {
		t.Fatal(err)
	}
	return video
}

func TestVideoBoundaries(t *testing.T) {
	m, events := recorder(t, MP4, 1, aac(t), h264(t))
	packet(t, m, 0, 0, au, true)
	packet(t, m, 1, time.Second, 0, false)
	if m.started {
		t.Fatal("started before video keyframe")
	}
	packet(t, m, 1, 2*time.Second, 500*time.Millisecond, true)
	packet(t, m, 0, 2*time.Second, au, false)
	packet(t, m, 1, 2500*time.Millisecond, 500*time.Millisecond, false)
	packet(t, m, 0, 3*time.Second, au, true)
	if len(*events) != 1 {
		t.Fatal("rotated on audio")
	}
	packet(t, m, 1, 4*time.Second, 0, true)
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	if len(*events) != 4 || (*events)[1].dur != time.Second+au {
		t.Fatalf("events %+v", *events)
	}
}

func TestAudioPause(t *testing.T) {
	m, _ := recorder(t, MP4, 10, aac(t), aac(t))
	packet(t, m, 0, 0, au, false)
	packet(t, m, 1, 0, au, false)
	packet(t, m, 1, time.Second, 0, false)
	packet(t, m, 0, au, au, false)
	if m.dur != time.Second+au {
		t.Errorf("duration %v", m.dur)
	}
	packet(t, m, 0, 5*time.Second, 0, false)
	if m.dur != 5*time.Second+au {
		t.Errorf("duration %v", m.dur)
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
}

func TestNVRAudioIndex(t *testing.T) {
	m, _ := recorder(t, NVR, 1, aac(t), aac(t))
	for i := range 48 {
		for idx := range 2 {
			packet(t, m, int8(idx), time.Duration(i)*au, 0, false)
		}
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(m.patch, "*/*/*/*.m"))
	if err != nil || len(files) != 1 {
		t.Fatalf("index %v %v", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	size := binary.Size(Data{}) + len(MIME)
	if len(b) != 2*size || binary.LittleEndian.Uint64(b[16:]) != 1002 || binary.LittleEndian.Uint64(b[size+16:]) != 21 {
		t.Fatalf("index %x", b)
	}
}

func TestExactVideoLimit(t *testing.T) {
	m, events := recorder(t, MP4, 1, h264(t))
	packet(t, m, 0, 0, 0, true)
	packet(t, m, 0, 500*time.Millisecond, 0, true)
	if len(*events) != 1 {
		t.Fatal("rotated before limit")
	}
	packet(t, m, 0, time.Second, 0, true)
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	if len(*events) != 4 || (*events)[1].dur != time.Second {
		t.Fatalf("events %+v", *events)
	}
}

func TestUntimedAudio(t *testing.T) {
	m, events := recorder(t, MP4, 1, aac(t), aac(t))
	for range 48 {
		packet(t, m, 0, 0, au, false)
		packet(t, m, 1, 0, au, false)
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	if len(*events) != 4 || (*events)[1].dur != 47*au || (*events)[3].dur != au {
		t.Fatalf("events %+v", *events)
	}
}

func TestDelayedAAC(t *testing.T) {
	m, events := recorder(t, MP4, 10, aac(t), aac(t))
	for idx, start := range []time.Duration{0, 5 * time.Second} {
		packet(t, m, int8(idx), start, au, false)
		packet(t, m, int8(idx), start+au, au, false)
	}
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	want := 5*time.Second + 2*au
	if len(*events) != 2 || (*events)[1].dur != want {
		t.Fatalf("want close duration %v, got %+v", want, *events)
	}
}

func TestDelayedAACAcrossRotation(t *testing.T) {
	m, events := recorder(t, MP4, 10, aac(t), aac(t))
	const start = 20 * time.Second
	packet(t, m, 0, start, 0, false)
	packet(t, m, 1, start+5*time.Second, 0, false)
	packet(t, m, 1, start+7*time.Second, 0, false)
	// At the limit the other track resumes and starts a fresh segment.
	packet(t, m, 0, start+10*time.Second, 0, false)
	packet(t, m, 1, start+13*time.Second, 0, false)
	if err := m.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	e := *events
	if len(e) != 4 || !e[0].open || e[0].dur != 0 ||
		e[1] != (event{false, "20000-27000-7021.mp4", 7*time.Second + au}) ||
		!e[2].open || e[2].dur != 0 ||
		e[3] != (event{false, "30000-33000-3021.mp4", 3*time.Second + au}) {
		t.Fatalf("events %+v", e)
	}
}
