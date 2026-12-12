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
	mu    sync.Mutex
	bytes [rtpBitrateSlots]int64
	sec   [rtpBitrateSlots]int64
	has   [rtpBitrateSlots]bool
	start time.Time
	open  bool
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
// has already dropped every byte starts a new window at at.
func (w *bitrateWindow) add(n int, at time.Time) {
	if w == nil || n <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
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
}

// drop forgets buckets older than the window. Caller holds w.mu.
// A bucket is still inside on the second it turns 60.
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
		if nowSec-w.sec[i] > rtpBitrateSlots {
			w.has[i] = false
			w.bytes[i] = 0
			continue
		}
		if w.bytes[i] > 0 {
			alive = true
		}
	}
	if !alive {
		w.open = false
		w.start = time.Time{}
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
		if age < 0 || age > rtpBitrateSlots {
			continue
		}
		sum += w.bytes[i]
	}
	if sum == 0 {
		return 0
	}
	return sum * 8 * int64(time.Second) / int64(elapsed)
}

// Bitrate returns this session's average RTP payload rate in bits per
// second. Counted bytes are the RTP payload after the header, CSRC,
// extension, and padding are removed, summed across every track; RTCP
// is not counted. Before the first payload byte the result is 0. Until
// 60 seconds have passed since the first byte of the current window,
// the result is those bits divided by the elapsed time; after that it
// is the bytes from the last 60 seconds times 8, divided by 60. A zero
// elapsed time returns 0. Bitrate may run while ReadPacket runs. Dial
// starts a new window, and HandleCodecDataChange keeps the current one.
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
