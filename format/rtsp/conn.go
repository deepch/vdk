package rtsp

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type connWithTimeout struct {
	Timeout    time.Duration // reader only
	keepalive  keepaliveState
	playback   atomic.Pointer[playback]
	readLimit  time.Time
	ctx        context.Context
	stopCancel func()
	net.Conn

	// Session negotiation and reader registration share the shutdown boundary.
	// Client copies point at the same connection. Never hold sessionMu for I/O.
	sessionMu      sync.Mutex
	session        string
	aggregateURI   string
	sessionTimeout time.Duration
	sessionFrozen  bool

	authMu                  sync.Mutex
	auth                    *clientAuth
	wmu                     writerLock // serializes RTSP requests and interleaved RTCP
	cseq                    uint
	stopping                atomic.Bool
	teardownOnce, closeOnce sync.Once
	socketOnce              sync.Once
	socketErr               error
	teardownErr, closeErr   error
	shutdownDeadline        time.Time
	readers                 sync.WaitGroup
}

// Interrupt blocked I/O without closing the socket needed by TEARDOWN.
func (c *connWithTimeout) watchCancellation() {
	done := make(chan struct{})
	stop := context.AfterFunc(c.ctx, func() {
		c.SetDeadline(time.Now())
		close(done)
	})
	// Join an in-flight callback before shutdown installs its own deadline.
	c.stopCancel = sync.OnceFunc(func() {
		if !stop() {
			<-done
		}
	})
}

func (self *connWithTimeout) Close() error {
	// Both a failed keepalive and normal shutdown can retire this socket.
	self.socketOnce.Do(func() {
		if self.stopCancel != nil {
			self.stopCancel()
		}
		self.socketErr = self.Conn.Close()
	})
	return self.socketErr
}

func (self *connWithTimeout) Read(p []byte) (n int, err error) {
	deadline := self.readLimit
	if self.Timeout > 0 && (deadline.IsZero() || time.Until(deadline) > self.Timeout) {
		deadline = time.Now().Add(self.Timeout)
	}
	if !deadline.IsZero() {
		self.Conn.SetReadDeadline(deadline)
	}
	// Cancellation may have raced the normal deadline update above.
	if self.ctx != nil && self.ctx.Err() != nil {
		return 0, self.ctx.Err()
	}
	return self.Conn.Read(p)
}

// write runs under wmu. Recheck after setting the normal deadline so a
// concurrent shutdown cannot leave an unbounded write in progress.
func (c *connWithTimeout) write(p []byte, deadline time.Time) (int, error) {
	c.Conn.SetWriteDeadline(deadline)
	if c.stopping.Load() {
		return 0, net.ErrClosed
	}
	if c.ctx != nil && c.ctx.Err() != nil {
		return 0, c.ctx.Err()
	}
	return c.Conn.Write(p)
}

// Keep control defaults separate from the media reader's idle timeout.
func operationTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return 10 * time.Second
	}
	return timeout
}

func operationDeadline(timeout time.Duration) time.Time {
	return time.Now().Add(operationTimeout(timeout))
}

// Only the synchronous reader may install a socket read limit. Once playback
// owns the socket, command timers belong to the response consumer.
func (c *connWithTimeout) limitReads(deadline time.Time) func() {
	c.readLimit = deadline
	return func() {
		c.readLimit = time.Time{}
		c.SetReadDeadline(time.Time{})
	}
}

// A command can queue behind a keepalive or a blocked interleaved RTCP
// write. Bound that wait without interrupting the current writer.
type writerLock struct {
	once sync.Once
	held chan struct{}
}

func (m *writerLock) init() { m.held = make(chan struct{}, 1) }
func (m *writerLock) Lock() {
	m.once.Do(m.init)
	m.held <- struct{}{}
}
func (m *writerLock) Unlock() { <-m.held }

func (m *writerLock) lockUntil(deadline time.Time) bool {
	m.once.Do(m.init)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case m.held <- struct{}{}:
		// The writer and timer may both be ready after the deadline.
		if !time.Now().Before(deadline) {
			m.Unlock()
			return false
		}
		return true
	case <-timer.C:
		return false
	}
}
