package rtsp

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type connWithTimeout struct {
	Timeout   time.Duration // reader only
	keepalive keepaliveState
	playback  atomic.Pointer[playback]
	readLimit time.Time
	net.Conn

	// Session negotiation and reader registration share the shutdown boundary.
	// Client copies point at the same connection. Never hold sessionMu for I/O.
	sessionMu      sync.Mutex
	session        string
	sessionTimeout time.Duration
	sessionFrozen  bool

	authMu                  sync.Mutex
	wmu                     sync.Mutex // serializes RTSP requests and interleaved RTCP
	cseq                    uint
	stopping                atomic.Bool
	teardownOnce, closeOnce sync.Once
	teardownErr, closeErr   error
	shutdownDeadline        time.Time
	readers                 sync.WaitGroup
}

func (self *connWithTimeout) Read(p []byte) (n int, err error) {
	deadline := self.readLimit
	if self.Timeout > 0 && (deadline.IsZero() || time.Until(deadline) > self.Timeout) {
		deadline = time.Now().Add(self.Timeout)
	}
	if !deadline.IsZero() {
		self.Conn.SetReadDeadline(deadline)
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
	return c.Conn.Write(p)
}
