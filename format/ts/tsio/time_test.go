package tsio

import (
	"testing"
	"time"
)

// PCR and PTS must stay right for long streams (#75).
func TestTimeRoundTrip(t *testing.T) {
	for _, tm := range []time.Duration{0, 40 * time.Millisecond, 10 * time.Minute, 26*time.Hour + 123*time.Millisecond} {
		if got := PCRToTime(TimeToPCR(tm)); got != tm {
			t.Errorf("PCR %v -> %v", tm, got)
		}
		// PTS has 33 bits (26.5 h) and 90 kHz resolution.
		want := tm % (time.Duration(1<<33) * time.Second / PTS_HZ)
		if got := TsToTime(TimeToTs(tm)); got-want > 11112*time.Nanosecond || want-got > 11112*time.Nanosecond {
			t.Errorf("PTS %v -> %v", tm, got)
		}
	}
	if pcr := TimeToPCR(10 * time.Minute); pcr>>15 != 600*90000 {
		t.Errorf("PCR base at 10 min = %d, want %d", pcr>>15, 600*90000)
	}
}
