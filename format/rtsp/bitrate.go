package rtsp

import (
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
	start  time.Time
	latest time.Time
	open   bool
}

func newBitrateWindow() *bitrateWindow {
	w := &bitrateWindow{}
	for i := range w.sec {
		w.sec[i] = -1
	}
	return w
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
// when both times carry a monotonic clock. Expired slots are dropped
// only when this sample's second differs from the newest byte.
func (w *bitrateWindow) add(n int, at time.Time) {
	if w == nil || n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.open && at.Sub(w.start) < 0 {
		return
	}
	if w.open {
		prev := int64(w.latest.Sub(w.start) / time.Second)
		next := int64(at.Sub(w.start) / time.Second)
		if next != prev {
			w.drop(at)
		}
	}
	if !w.open {
		w.start = at
		w.open = true
	}
	sec := int64(at.Sub(w.start) / time.Second)
	i := bitrateSlot(sec)
	if w.sec[i] != sec {
		w.bytes[i] = 0
		w.sec[i] = sec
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
		w.sec[i] = -1
	}
	w.start = time.Time{}
	w.latest = time.Time{}
	w.open = false
}

// drop forgets buckets whose age is 60 seconds or more. Caller holds
// w.mu. Ages 0 through 59 stay. An empty slot has sec -1. add calls
// drop only when the elapsed second changes, and it does so before
// the write, so the slot of an expired second is free before reuse.
func (w *bitrateWindow) drop(now time.Time) {
	if !w.open {
		return
	}
	nowSec := int64(now.Sub(w.start) / time.Second)
	alive := false
	for i := range w.bytes {
		if w.sec[i] < 0 {
			continue
		}
		if nowSec-w.sec[i] >= rtpBitrateSlots {
			w.sec[i] = -1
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

// bitrate is the payload rate at at, in bits per second. No time
// elapsed since the first byte returns 0. A positive elapsed shorter
// than one second still uses one second as the divisor. Once the
// window has been open for rtpBitrateWindow, the divisor is that long
// even if at is later.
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
		if w.sec[i] < 0 || w.bytes[i] == 0 {
			continue
		}
		age := nowSec - w.sec[i]
		if age < 0 || age >= rtpBitrateSlots {
			continue
		}
		sum += w.bytes[i]
	}
	// sum*8*1000 overflows int64 near 1e15 bytes in the window.
	// elapsed is at least one second, so the divisor is not zero.
	return sum * 8 * 1000 / elapsed.Milliseconds()
}

// Bitrate returns this session's average RTP payload rate in bits per
// second. Counted bytes are the RTP payload after the header, CSRC,
// extension, and padding are removed, summed across every track; RTCP
// is not counted. Before the first payload byte the result is 0. No
// time elapsed since that byte returns 0. Until 60 seconds have passed
// since the first byte of the current window, the result is those bits
// divided by the elapsed time, and that divisor is at least one second.
// After that the result is the bytes of age 0 through 59 seconds times
// 8, divided by 60. A byte whose age is 60 seconds is outside the
// window. Seconds are measured from the first byte with time.Sub, so a
// wall-clock step does not move them. A query does not change the
// window: a time earlier than the newest byte is answered as of that
// byte. Bitrate may run while ReadPacket runs. Dial starts a new
// window, and HandleCodecDataChange keeps the current one.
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
