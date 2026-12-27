package av

import (
	"bytes"
	"testing"
)

func TestAudioFrameSlice(t *testing.T) {
	// Packed stereo S16: 4 bytes per sample in one plane.
	packed := AudioFrame{SampleFormat: S16, ChannelLayout: CH_STEREO, SampleRate: 8000, SampleCount: 4,
		Data: [][]byte{{0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3}}}
	s := packed.Slice(1, 3)
	if s.SampleCount != 2 || !bytes.Equal(s.Data[0], []byte{1, 1, 1, 1, 2, 2, 2, 2}) {
		t.Fatalf("packed: %d %v", s.SampleCount, s.Data)
	}
	if c := s.Concat(packed.Slice(3, 4)); c.SampleCount != 3 || len(c.Data[0]) != 12 {
		t.Fatalf("concat: %d %v", c.SampleCount, c.Data)
	}

	// Planar stereo S16: 2 bytes per sample in each plane.
	planar := AudioFrame{SampleFormat: S16P, ChannelLayout: CH_STEREO, SampleRate: 8000, SampleCount: 3,
		Data: [][]byte{{0, 0, 1, 1, 2, 2}, {5, 5, 6, 6, 7, 7}}}
	s = planar.Slice(1, 3)
	if s.SampleCount != 2 || !bytes.Equal(s.Data[0], []byte{1, 1, 2, 2}) || !bytes.Equal(s.Data[1], []byte{6, 6, 7, 7}) {
		t.Fatalf("planar: %d %v", s.SampleCount, s.Data)
	}
	if planar.Data[0][0] != 0 {
		t.Fatal("source changed")
	}
}
