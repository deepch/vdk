package pktque

import (
	"testing"
	"time"

	"github.com/deepch/vdk/av"
)

func TestFixTime(t *testing.T) {
	for _, tc := range []struct {
		name            string
		zero, increment bool
		input, want     []int
	}{
		{"disabled", false, false, []int{0, 40, 40, 20, 521}, []int{0, 40, 40, 20, 521}},
		{"zero origin", true, false, []int{0, 40, 80}, []int{0, 40, 80}},
		{"offset only", true, false, []int{100, 140, 140, 90, 591}, []int{0, 40, 40, -10, 491}},
		{"increment from zero", false, true, []int{0, 0, 501, 541}, []int{0, 0, 0, 40}},
		{"increment from offset", false, true, []int{100, 600, 1101, 1081, 1121}, []int{100, 600, 600, 600, 640}},
		{"both from zero", true, true, []int{0, 40, 80, 580, 1081, 1041, 1081}, []int{0, 40, 80, 580, 580, 580, 620}},
		{"both from offset", true, true, []int{100, 100, 601, 641}, []int{0, 0, 0, 40}},
		{"rollback at zero", true, true, []int{100, 80, 120}, []int{0, 0, 40}},
		{"exact limit at zero", true, true, []int{0, 500, 1001, 1041}, []int{0, 500, 500, 540}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := FixTime{StartFromZero: tc.zero, MakeIncrement: tc.increment}
			for i, ms := range tc.input {
				// Alternating audio and video share the same origin and corrections.
				p := av.Packet{Idx: int8(i % 2), Time: time.Duration(ms) * time.Millisecond}
				drop, err := f.ModifyPacket(&p, nil, 0, 1)
				if want := time.Duration(tc.want[i]) * time.Millisecond; err != nil || drop || p.Time != want {
					t.Fatalf("packet %d (%d ms): got %v, drop=%v, err=%v, want %v", i, ms, p.Time, drop, err, want)
				}
			}
		})
	}
}
