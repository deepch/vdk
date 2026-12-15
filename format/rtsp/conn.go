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
	sessionTimeout time.Duration
	sessionFrozen  bool

	authMu                  sync.Mutex
	auth                    *clientAuth
	wmu                     sync.Mutex // serializes RTSP requests and interleaved RTCP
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
func (c *connWithTimeout) write(p []byte, timeout time.Duration) (int, error) {
	if timeout > 0 {
		c.Conn.SetWriteDeadline(time.Now().Add(timeout))
	}
	if c.stopping.Load() {
		return 0, net.ErrClosed
	}
	if c.ctx != nil && c.ctx.Err() != nil {
		return 0, c.ctx.Err()
	}
	return c.Conn.Write(p)
}
