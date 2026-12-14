package rtsp

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type connWithTimeout struct {
	Timeout   time.Duration // reader only
	wmu       sync.Mutex
	cseq      uint
	keepalive keepaliveState
	playback  atomic.Pointer[playback]
	shutdown  atomic.Pointer[time.Time]
	readLimit time.Time
	net.Conn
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

func (self *connWithTimeout) write(p []byte, timeout time.Duration) (n int, err error) {
	if timeout > 0 {
		if err := self.Conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return 0, err
		}
		defer self.Conn.SetWriteDeadline(time.Time{})
	}
	if deadline := self.shutdown.Load(); deadline != nil {
		if err := self.Conn.SetWriteDeadline(*deadline); err != nil {
			return 0, err
		}
	}
	return self.Conn.Write(p)
}
