// Package pubsub implements the publisher-subscribers model used in
// multi-channel streaming: one writer, any number of readers, each with
// its own cursor into a shared buffer of recent packets.
package pubsub

import (
	"io"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/pktque"
)

//        time
// ----------------->
//
// V-A-V-V-A-V-V-A-V-V
// |                 |
// 0        5        10
// head             tail
// oldest          latest
//

// DefaultMaxPackets bounds the buffer when key frames are rare or absent
// (audio-only streams).
const DefaultMaxPackets = 4096

// Queue is a thread-safe packet buffer with one publisher and many
// subscribers. Once a stream has video, the buffer starts at a key frame
// and holds at most MaxGopCount groups of pictures, so any cursor can
// start decoding at once; only a GOP longer than MaxPackets is cut.
type Queue struct {
	buf                      *pktque.Buf
	lock                     *sync.RWMutex
	cond                     *sync.Cond
	curgopcount, maxgopcount int
	maxpkts                  int
	streams                  []av.CodecData
	videoidx                 int
	closed                   bool
	gen                      int // bumped when WriteHeader replaces codecs
}

// NewQueue creates a queue that keeps two GOPs.
func NewQueue() *Queue {
	q := &Queue{}
	q.buf = pktque.NewBuf()
	q.maxgopcount = 2
	q.maxpkts = DefaultMaxPackets
	q.lock = &sync.RWMutex{}
	q.cond = sync.NewCond(q.lock.RLocker())
	q.videoidx = -1
	return q
}

// SetMaxGopCount sets how many complete GOPs are kept (at least 1).
func (self *Queue) SetMaxGopCount(n int) {
	self.lock.Lock()
	self.maxgopcount = max(n, 1)
	self.lock.Unlock()
}

// SetMaxPackets caps the number of buffered packets (at least 1).
func (self *Queue) SetMaxPackets(n int) {
	self.lock.Lock()
	self.maxpkts = max(n, 1)
	self.lock.Unlock()
}

// WriteHeader sets the codecs. When they replace earlier ones, buffered
// packets are dropped: they cannot be decoded with the new codecs, and
// cursors continue from the next key frame.
func (self *Queue) WriteHeader(streams []av.CodecData) error {
	self.lock.Lock()

	if self.streams != nil {
		for self.buf.Count > 0 {
			self.buf.Pop()
		}
		self.curgopcount = 0
		self.gen++
	}
	self.streams = streams
	self.videoidx = -1
	for i, stream := range streams {
		if stream != nil && stream.Type().IsVideo() {
			self.videoidx = i
			break
		}
	}
	self.cond.Broadcast()

	self.lock.Unlock()

	return nil
}

func (self *Queue) WriteTrailer() error {
	return nil
}

// Close ends the queue: once the buffered packets are read, every
// cursor's ReadPacket returns io.EOF.
func (self *Queue) Close() (err error) {
	self.lock.Lock()

	self.closed = true
	self.cond.Broadcast()

	self.lock.Unlock()
	return
}

func (self *Queue) isKey(pkt av.Packet) bool {
	return self.videoidx != -1 && int(pkt.Idx) == self.videoidx && pkt.IsKeyFrame
}

// WritePacket appends a packet; the oldest GOP is discarded when the
// buffer is full.
func (self *Queue) WritePacket(pkt av.Packet) (err error) {
	self.lock.Lock()

	self.buf.Push(pkt)
	if self.isKey(pkt) {
		self.curgopcount++
	}

	// Drop whole GOPs beyond maxgopcount so the buffer starts at a key
	// frame.
	for self.buf.Count > 1 && self.curgopcount > self.maxgopcount {
		if self.isKey(self.buf.Pop()) {
			self.curgopcount--
		}
		for self.buf.Count > 1 && !self.isKey(self.buf.Get(self.buf.Head)) {
			self.buf.Pop()
		}
	}
	// A GOP longer than maxpkts is trimmed one packet at a time, so
	// readers inside it keep going; new readers wait for a key frame.
	for self.buf.Count > self.maxpkts {
		if self.isKey(self.buf.Pop()) {
			self.curgopcount--
		}
	}

	self.cond.Broadcast()

	self.lock.Unlock()
	return
}

// newestKey returns the position of the newest buffered key frame.
func (self *Queue) newestKey() (pktque.BufPos, bool) {
	buf := self.buf
	for i := buf.Tail - 1; buf.IsValidPos(i); i-- {
		if self.isKey(buf.Get(i)) {
			return i, true
		}
	}
	return 0, false
}

// QueueCursor reads a Queue without consuming it. Its position is fixed
// when it is created. One goroutine reads a cursor; Close may be called
// from any goroutine.
type QueueCursor struct {
	que     *Queue
	pos     pktque.BufPos
	waitKey bool // skip packets up to the next video key frame
	gen     int  // codec generation the cursor has seen
	closed  bool // guarded by que.lock
}

func (self *Queue) newCursor(init func(q *Queue) (pktque.BufPos, bool)) *QueueCursor {
	c := &QueueCursor{que: self}
	self.lock.RLock()
	c.gen = self.gen
	c.pos, c.waitKey = init(self)
	self.lock.RUnlock()
	return c
}

// Latest creates a cursor at the next packet to be written.
func (self *Queue) Latest() *QueueCursor {
	return self.newCursor(func(q *Queue) (pktque.BufPos, bool) {
		return q.buf.Tail, false
	})
}

// Oldest creates a cursor at the oldest buffered packet.
func (self *Queue) Oldest() *QueueCursor {
	return self.newCursor(func(q *Queue) (pktque.BufPos, bool) {
		return q.buf.Head, false
	})
}

// DelayedTime creates a cursor about dur before the newest packet.
func (self *Queue) DelayedTime(dur time.Duration) *QueueCursor {
	return self.newCursor(func(q *Queue) (pktque.BufPos, bool) {
		buf := q.buf
		i := buf.Tail - 1
		if buf.IsValidPos(i) {
			end := buf.Get(i)
			for buf.IsValidPos(i) {
				if end.Time-buf.Get(i).Time > dur {
					break
				}
				i--
			}
		}
		return i + 1, false
	})
}

// DelayedGopCount creates a cursor at the n-th newest key frame, or the
// oldest one buffered. DelayedGopCount(1) starts at the newest key frame,
// so a new viewer gets a picture at once; DelayedGopCount(0) waits for the
// next key frame. If no key frame is buffered the cursor waits for the
// next one. Streams without video start at the newest packet.
func (self *Queue) DelayedGopCount(n int) *QueueCursor {
	return self.newCursor(func(q *Queue) (pktque.BufPos, bool) {
		buf := q.buf
		if q.streams == nil {
			// Codecs unknown yet: wait for a key frame if there is video.
			return buf.Tail, true
		}
		if q.videoidx == -1 {
			return buf.Tail, false
		}
		var found pktque.BufPos
		gops := 0
		for i := buf.Tail - 1; buf.IsValidPos(i) && gops < n; i-- {
			if q.isKey(buf.Get(i)) {
				found = i
				gops++
			}
		}
		if gops == 0 {
			return buf.Tail, true
		}
		return found, false
	})
}

// Streams waits for the codecs and returns them.
func (self *QueueCursor) Streams() (streams []av.CodecData, err error) {
	self.que.cond.L.Lock()
	for self.que.streams == nil && !self.que.closed && !self.closed {
		self.que.cond.Wait()
	}
	if self.que.streams != nil && !self.closed {
		streams = self.que.streams
	} else {
		err = io.EOF
	}
	self.que.cond.L.Unlock()
	return
}

// Close makes this cursor's pending and later ReadPacket calls return
// io.EOF. It is safe to call from any goroutine and more than once.
func (self *QueueCursor) Close() error {
	self.que.lock.Lock()
	self.closed = true
	self.que.cond.Broadcast()
	self.que.lock.Unlock()
	return nil
}

// ReadPacket returns the next packet, waiting for it if needed. A reader
// that falls behind the buffer jumps to the newest key frame (or waits for
// the next one), so it never gets a GOP without its key frame. After the
// codecs change (WriteHeader) it also resumes at a key frame; Streams
// returns the new codecs.
func (self *QueueCursor) ReadPacket() (pkt av.Packet, err error) {
	q := self.que
	q.cond.L.Lock()
	defer q.cond.L.Unlock()
	buf := q.buf
	for {
		if self.closed {
			return av.Packet{}, io.EOF
		}
		if self.gen != q.gen {
			self.gen = q.gen
			self.waitKey = q.videoidx != -1
		}
		if self.pos.LT(buf.Head) {
			if key, ok := q.newestKey(); ok {
				self.pos = key
			} else {
				self.pos = buf.Tail
				self.waitKey = q.videoidx != -1
			}
		} else if self.pos.GT(buf.Tail) {
			self.pos = buf.Tail
		}
		if buf.IsValidPos(self.pos) {
			pkt = buf.Get(self.pos)
			self.pos++
			if self.waitKey && q.videoidx != -1 {
				if !q.isKey(pkt) {
					continue
				}
			}
			self.waitKey = false
			return pkt, nil
		}
		if q.closed {
			return av.Packet{}, io.EOF
		}
		q.cond.Wait()
	}
}
