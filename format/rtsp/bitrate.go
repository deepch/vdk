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
	mu        sync.Mutex
	bytes     [rtpBitrateSlots]int64
	sec       [rtpBitrateSlots]int64
	has       [rtpBitrateSlots]bool
	start     time.Time
	latest    int64
	open      bool
	latestSet bool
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
// has already dropped every byte starts a new window at at. A wall
// time before the window start, or before the newest saved second,
// starts a new window too.
func (w *bitrateWindow) add(n int, at time.Time) {
	if w == nil || n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rewind(at)
	w.drop(at)
	if !w.open {
		w.start = at
		w.open = true
	}
	sec := at.Unix()
	i := bitrateSlot(sec)
	if !w.has[i] || w.sec[i] != sec {
		w.bytes[i] = 0
		w.sec[i] = sec
		w.has[i] = true
	}
	w.bytes[i] += int64(n)
	if !w.latestSet || sec > w.latest {
		w.latest = sec
		w.latestSet = true
	}
}

// rewind starts the window over when at is before the start on the
// wall clock, or before the newest saved Unix second. Caller holds w.mu.
// UnixNano is the wall time, so a monotonic reading on at does not hide
// a step backward.
func (w *bitrateWindow) rewind(at time.Time) {
	if !w.open {
		return
	}
	if at.UnixNano() < w.start.UnixNano() || (w.latestSet && at.Unix() < w.latest) {
		w.clear()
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
	w.latest = 0
	w.open = false
	w.latestSet = false
}

// drop forgets buckets whose age is 60 seconds or more. Caller holds
// w.mu. Ages 0 through 59 stay. drop runs before add writes, so the
// slot of an expired second is free before that second is reused.
func (w *bitrateWindow) drop(now time.Time) {
	if !w.open {
		return
	}
	nowSec := now.Unix()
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
	w.rewind(at)
	w.drop(at)
	if !w.open {
		return 0
	}
	elapsed := at.Sub(w.start)
	if elapsed <= 0 {
		return 0
	}
	if elapsed > rtpBitrateWindow {
		elapsed = rtpBitrateWindow
	}
	nowSec := at.Unix()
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
// the result is those bits divided by the elapsed time; after that it
// is the bytes of age 0 through 59 seconds times 8, divided by 60. A
// byte whose age is 60 seconds is outside the window. A zero elapsed
// time returns 0. A wall-clock time before the newest second or before
// the window start starts a new window. Bitrate may run while
// ReadPacket runs. Dial starts a new window, and HandleCodecDataChange
// keeps the current one.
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
