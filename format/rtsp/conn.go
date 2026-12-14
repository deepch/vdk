package rtsp

import (
	"context"
	"net"
	"time"
)

type connWithTimeout struct {
	ctx        context.Context
	stopCancel func() bool
	Timeout    time.Duration
	readLimit  time.Time
	net.Conn
}

func (self *connWithTimeout) Close() error {
	if self.stopCancel != nil {
		self.stopCancel()
	}
	return self.Conn.Close()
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

func (self *connWithTimeout) Write(p []byte) (n int, err error) {
	if self.Timeout > 0 {
		self.Conn.SetWriteDeadline(time.Now().Add(self.Timeout))
	}
	return self.Conn.Write(p)
}
