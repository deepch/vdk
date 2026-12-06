package aacparser

import "testing"

// Values from ISO/IEC 14496-3, Audio Object Types.
func TestAudioObjectTypes(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want int
	}{
		{"LC", AOT_AAC_LC, 2}, {"SBR", AOT_SBR, 5}, {"HVXC", AOT_HVXC, 9},
		{"TTSI", AOT_TTSI, 12}, {"ER_AAC_LC", AOT_ER_AAC_LC, 17},
		{"ER_AAC_LTP", AOT_ER_AAC_LTP, 19}, {"ER_AAC_LD", AOT_ER_AAC_LD, 23},
		{"PS", AOT_PS, 29}, {"ESCAPE", AOT_ESCAPE, 31}, {"L1", AOT_L1, 32},
		{"ALS", AOT_ALS, 36}, {"ER_AAC_ELD", AOT_ER_AAC_ELD, 39},
	} {
		if c.got != c.want {
			t.Errorf("AOT_%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}
