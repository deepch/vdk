package rtsp

import (
	"net"
	"sync"
	"time"
)

// Per connection, so a codec change never duplicates the timer or CSeq.
type keepaliveState struct {
	mu     sync.Mutex
	stop   chan struct{}
	done   chan struct{}
	closed bool
	last   time.Time
}

func (c *Client) keepAliveInterval() time.Duration {
	if c.RtpKeepAliveTimeout <= 0 && c.udp != nil {
		return udpKeepAlive
	}
	return c.RtpKeepAliveTimeout
}

func (c *Client) keepaliveRequest() Request {
	req := Request{Method: "OPTIONS", Uri: c.requestUri}
	if c.session != "" {
		req.Header = []string{"Session: " + c.session}
	}
	return req
}

// SendRtpKeepalive retains the manual interval check for clients using
// low-level requests. After PLAY the connection timer owns the schedule.
func (c *Client) SendRtpKeepalive() error {
	period := c.keepAliveInterval()
	if period <= 0 {
		return nil
	}
	k := &c.conn.keepalive
	k.mu.Lock()
	if k.closed {
		k.mu.Unlock()
		return net.ErrClosed
	}
	if k.done != nil {
		k.mu.Unlock()
		return nil
	}
	due := !k.last.IsZero() && time.Since(k.last) >= period
	if k.last.IsZero() || due {
		k.last = time.Now()
	}
	k.mu.Unlock()
	if !due {
		return nil
	}
	_, err := c.writeTimed(c.keepaliveRequest(), keepaliveTimeout(c.RtspTimeout))
	return err
}

func keepaliveTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return timeout
}

// The timer only writes. TCP continues to read on demand (including
// probe), UDP has drainRTSP. Neither needs a new media queue.
func (c *Client) startKeepalive() error {
	k := &c.conn.keepalive
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return net.ErrClosed
	}
	period := c.keepAliveInterval()
	if period <= 0 || k.done != nil {
		return nil
	}
	stop, done := make(chan struct{}), make(chan struct{})
	k.stop, k.done = stop, done
	req := c.keepaliveRequest()
	timeout := keepaliveTimeout(c.RtspTimeout)
	// Snapshot the request configuration before returning from PLAY.
	writer := &Client{
		conn:        c.conn,
		Headers:     append([]string(nil), c.Headers...),
		DebugRtsp:   c.DebugRtsp,
		authHeaders: c.authHeaders,
	}
	go func() {
		defer close(done)
		timer := time.NewTimer(period)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				if _, err := writer.writeTimed(req, timeout); err != nil {
					// A partial request cannot be retried on this byte stream.
					writer.conn.Conn.Close()
					return
				}
				timer.Reset(period)
			}
		}
	}()
	return nil
}

// Closing the socket before joining also interrupts a blocked RTCP writer
// holding wmu. Never hold the lifecycle lock while waiting for I/O.
func (c *connWithTimeout) stopKeepalive(closeConn bool) error {
	k := &c.keepalive
	k.mu.Lock()
	if closeConn {
		k.closed = true
	}
	if k.stop != nil {
		close(k.stop)
		k.stop = nil
	}
	done := k.done
	k.mu.Unlock()
	var err error
	if closeConn {
		err = c.Conn.Close()
	}
	if done != nil {
		<-done
		k.mu.Lock()
		if k.done == done {
			k.done = nil
		}
		k.mu.Unlock()
	}
	return err
}
