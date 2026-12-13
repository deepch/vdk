package rtsp

import (
	"math"
	"math/bits"
	"sync"
	"time"
)

// rtpBitrateWindow is the fixed averaging window. It is not configurable.
const rtpBitrateWindow = 60 * time.Second

// rtpBitrateSlots is one bucket per second of rtpBitrateWindow.
const rtpBitrateSlots = 60

// bitrateWindow is the session's RTP payload totals, one bucket per
// second. The mutex lives here, not in Client: HandleCodecDataChange
// copies Client, and a copied mutex would split the lock.
type bitrateWindow struct {
	mu     sync.Mutex
	bytes  [rtpBitrateSlots]int64
	sec    [rtpBitrateSlots]int64
	has    [rtpBitrateSlots]bool
	start  time.Time
	latest time.Time
	open   bool
}

func newBitrateWindow() *bitrateWindow {
	return &bitrateWindow{}
}

func bitrateSlot(sec int64) int {
	m := sec % rtpBitrateSlots
	if m < 0 {
		m += rtpBitrateSlots
	}
	return int(m)
}

// add records n payload bytes at at. n <= 0 does nothing. A gap that
// has already dropped every byte starts a new window at at. A sample
// before the window start is ignored and does not clear the window.
// Seconds are at.Sub(start), so a wall-clock step does not move them
// when both times carry a monotonic clock.
func (w *bitrateWindow) add(n int, at time.Time) {
	if w == nil || n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.open && at.Sub(w.start) < 0 {
		return
	}
	w.drop(at)
	if !w.open {
		w.start = at
		w.open = true
	}
	sec := int64(at.Sub(w.start) / time.Second)
	i := bitrateSlot(sec)
	if !w.has[i] || w.sec[i] != sec {
		w.bytes[i] = 0
		w.sec[i] = sec
		w.has[i] = true
	}
	w.bytes[i] += int64(n)
	if w.latest.IsZero() || at.After(w.latest) {
		w.latest = at
	}
}

// clear drops every bucket and closes the window. Caller holds w.mu.
// The mutex stays put.
func (w *bitrateWindow) clear() {
	for i := range w.bytes {
		w.bytes[i] = 0
		w.sec[i] = 0
		w.has[i] = false
	}
	w.start = time.Time{}
	w.latest = time.Time{}
	w.open = false
}

// drop forgets buckets whose age is 60 seconds or more. Caller holds
// w.mu. Ages 0 through 59 stay. drop runs before add writes, so the
// slot of an expired second is free before that second is reused.
func (w *bitrateWindow) drop(now time.Time) {
	if !w.open {
		return
	}
	nowSec := int64(now.Sub(w.start) / time.Second)
	alive := false
	for i := range w.bytes {
		if !w.has[i] {
			continue
		}
		if nowSec-w.sec[i] >= rtpBitrateSlots {
			w.has[i] = false
			w.bytes[i] = 0
			continue
		}
		if w.bytes[i] > 0 {
			alive = true
		}
	}
	if !alive {
		w.clear()
	}
}

// bitrate is the payload rate at at, in bits per second.
// Elapsed zero returns 0. Once the window has been open for
// rtpBitrateWindow, the divisor is that long even if at is later.
func (w *bitrateWindow) bitrate(at time.Time) int64 {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.open {
		return 0
	}
	// Bitrate reads time.Now before it takes the lock. A packet reader
	// may already have recorded a later instant. Answer as of that
	// instant and do not clear the window.
	if at.Before(w.latest) {
		at = w.latest
	}
	elapsed := at.Sub(w.start)
	if elapsed <= 0 {
		return 0
	}
	// A few milliseconds of bytes would otherwise report gigabits.
	if elapsed < time.Second {
		elapsed = time.Second
	}
	if elapsed > rtpBitrateWindow {
		elapsed = rtpBitrateWindow
	}
	nowSec := int64(at.Sub(w.start) / time.Second)
	var sum int64
	for i := range w.bytes {
		if !w.has[i] || w.bytes[i] == 0 {
			continue
		}
		age := nowSec - w.sec[i]
		if age < 0 || age >= rtpBitrateSlots {
			continue
		}
		sum += w.bytes[i]
	}
	return wideRate(sum, elapsed)
}

// wideRate is sum*8*1e9/elapsed, truncated toward zero. The product is
// 128 bits wide so a window past about 1.15e9 bytes stays positive.
// A quotient that does not fit in int64 is MaxInt64; Div64 would panic
// when the high half is at least the divisor.
func wideRate(sum int64, elapsed time.Duration) int64 {
	if sum <= 0 || elapsed <= 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(sum), 8*uint64(time.Second))
	div := uint64(elapsed)
	if hi >= div || hi > uint64(math.MaxInt64) {
		return math.MaxInt64
	}
	q, _ := bits.Div64(hi, lo, div)
	if q > uint64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(q)
}

// Bitrate returns this session's average RTP payload rate in bits per
// second. Counted bytes are the RTP payload after the header, CSRC,
// extension, and padding are removed, summed across every track; RTCP
// is not counted. Before the first payload byte the result is 0. Until
// 60 seconds have passed since the first byte of the current window,
// the result is those bits divided by the elapsed time, and the
// divisor is at least one second. After that the result is the bytes
// of age 0 through 59 seconds times 8, divided by 60. A
// byte whose age is 60 seconds is outside the window. A zero elapsed
// time returns 0. Seconds are measured from the first byte with
// time.Sub, so a wall-clock step does not move them. A query does not
// change the window: a time earlier than the newest byte is answered
// as of that byte. Bitrate may run while ReadPacket runs. Dial starts
// a new window, and HandleCodecDataChange keeps the current one.
func (self *Client) Bitrate() int64 {
	if self == nil || self.bitrate == nil {
		return 0
	}
	return self.bitrate.bitrate(time.Now())
}

// countPayload adds an RTP payload that handleRtpPacket has already
// measured. A nil window, as on a zero Client, does nothing.
func (self *Client) countPayload(n int) {
	if self == nil || self.bitrate == nil || n <= 0 {
		return
	}
	self.bitrate.add(n, time.Now())
}
