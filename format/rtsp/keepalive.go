package rtsp

import (
	"net"
	"sync"
	"time"
)

// Per connection, so a codec change never duplicates the timer or CSeq.
type keepaliveState struct {
	mu      sync.Mutex
	stop    chan struct{}
	done    chan struct{}
	closed  bool
	writing bool
	last    time.Time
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
	c.conn.wmu.Lock()
	defer c.conn.wmu.Unlock()
	_, err := c.writeRequestLocked(c.keepaliveRequest(), keepaliveTimeout(c.RtspTimeout), manualRequest)
	return err
}

func keepaliveTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return timeout
}

// Hand off the control reader only after the final PLAY response.
// TCP without periodic OPTIONS retains its synchronous read path.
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
	p := c.conn.playback.Load()
	if p == nil {
		p = &playback{
			blocks: make(chan []byte, maxPlaybackBlocks),
			full:   make(chan struct{}),
			cancel: make(chan struct{}),
			done:   make(chan struct{}),
		}
		reader := *c
		reader.RtspTimeout = 0
		c.conn.SetReadDeadline(time.Time{})
		c.conn.playback.Store(p)
		go p.run(&reader)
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
			case <-p.done:
				return
			case <-stop:
				return
			case <-timer.C:
				writer.conn.wmu.Lock()
				// Stop may have interrupted a preceding RTCP write.
				select {
				case <-stop:
					writer.conn.wmu.Unlock()
					return
				default:
				}
				_, err := writer.writeRequestLocked(req, timeout, timerRequest)
				writer.conn.wmu.Unlock()
				if err != nil {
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
	p := c.playback.Load()
	if closeConn && !k.closed {
		k.closed = true
		if p != nil {
			close(p.cancel)
		}
	}
	if k.stop != nil {
		if k.writing && !closeConn {
			// Interrupt OPTIONS before joining. TEARDOWN reinstalls the
			// original absolute deadline after obtaining the writer lock.
			c.SetWriteDeadline(time.Now())
		}
		close(k.stop)
		k.stop = nil
	}
	done := k.done
	k.mu.Unlock()
	var err error
	if closeConn {
		err = c.Conn.Close()
		if p != nil {
			<-p.done
		}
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

// Serialize deadline installation with cancellation, never the write itself.
// A cancelled write that sent no bytes leaves the stream usable for TEARDOWN.
func (c *connWithTimeout) writeOptions(data []byte, timeout time.Duration) error {
	k := &c.keepalive
	k.mu.Lock()
	if k.stop == nil {
		k.mu.Unlock()
		return nil
	}
	if err := c.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		k.mu.Unlock()
		return err
	}
	k.writing = true
	k.mu.Unlock()
	n, err := c.Conn.Write(data)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writing = false
	c.SetWriteDeadline(time.Time{})
	if n == 0 && k.stop == nil {
		return nil
	}
	return err
}
