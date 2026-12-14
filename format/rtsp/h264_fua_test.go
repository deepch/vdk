package rtsp

import (
	"bytes"
	"testing"
)

func TestH264FUAGapRecovery(t *testing.T) {
	for _, seq := range []uint16{10, 65535} {
		c := testClient()
		f := fuA(idrSlice1, 3)
		lost := feed(t, c,
			block(0, h264PT, false, seq, 1000, f[0]),
			block(0, h264PT, true, seq+2, 1000, f[2]),
		)
		if len(lost) != 0 {
			t.Errorf("start %d: emitted incomplete NAL %x", seq, lost[0].Data)
		}
		got := feed(t, c,
			block(0, h264PT, false, seq+3, 4600, f[0]),
			block(0, h264PT, false, seq+4, 4600, f[1]),
			block(0, h264PT, true, seq+5, 4600, f[2]),
		)
		if len(got) != 1 || !got[0].IsKeyFrame || !bytes.Equal(got[0].Data, avcc(idrSlice1)) {
			t.Fatalf("start %d: recovery packets %+v", seq, got)
		}
	}
}

func TestH264FUASequenceWrap(t *testing.T) {
	f := fuA(idrSlice1, 3)
	got := feed(t, testClient(),
		block(0, h264PT, false, 65534, 1000, f[0]),
		block(0, h264PT, false, 65535, 1000, f[1]),
		block(0, h264PT, true, 0, 1000, f[2]),
	)
	if len(got) != 1 || !got[0].IsKeyFrame || !bytes.Equal(got[0].Data, avcc(idrSlice1)) {
		t.Fatalf("wrap packets %+v", got)
	}
}

func TestH264FUASourceChange(t *testing.T) {
	f := fuA(idrSlice1, 2)
	end := block(0, h264PT, true, 2, 1000, f[1])
	end[4+8] = 1 // Different RTP SSRC.
	if got := feed(t, testClient(), block(0, h264PT, false, 1, 1000, f[0]), end); len(got) != 0 {
		t.Fatalf("joined fragments from different sources: %x", got[0].Data)
	}
}
