package rtsp

import (
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// Per connection, so a codec change never duplicates the timer or CSeq.
type keepaliveState struct {
	mu         sync.Mutex
	stop       chan struct{}
	done       chan struct{}
	closed     bool
	writing    bool
	partialErr error
	last       time.Time
	period     time.Duration
	reset      chan time.Duration
}

func (c *Client) keepaliveRequest() Request {
	req := Request{Method: "OPTIONS", Uri: c.requestUri}
	if id := c.sessionID(); id != "" {
		req.Header = []string{"Session: " + id}
	}
	return req
}

// SendRtpKeepalive retains the manual interval check for clients using
// low-level requests. After PLAY the connection timer owns the schedule.
func (c *Client) SendRtpKeepalive() error {
	deadline := time.Now().Add(keepaliveTimeout(c.RtspTimeout))
	conn := c.conn
	if conn == nil {
		if c.keepAliveInterval() <= 0 {
			return nil
		}
		return net.ErrClosed
	}
	k := &conn.keepalive
	k.mu.Lock()
	period := c.keepAliveInterval()
	if period <= 0 {
		k.mu.Unlock()
		return nil
	}
	if k.closed || conn.stopping.Load() {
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
	if !conn.wmu.lockUntil(deadline) {
		return os.ErrDeadlineExceeded
	}
	defer conn.wmu.Unlock()
	if conn.stopping.Load() {
		return net.ErrClosed
	}
	_, err := c.writeRequestLocked(c.keepaliveRequest(), deadline, manualRequest)
	return err
}

func keepaliveTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return timeout
}

// Only a matching successful PLAY may refine an active session. Keep
// unsolicited responses frozen and leave the timer owner in charge of Reset.
func (c *Client) acceptPlay(res *Response) error {
	if !c.applySession(res.Headers.Get("Session"), true) {
		return nil
	}
	k := &c.conn.keepalive
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stop == nil {
		return nil
	}
	period := c.keepAliveInterval()
	if period == k.period {
		return nil
	}
	k.period = period
	// Replace a pending update without waiting for a blocked OPTIONS write.
	select {
	case <-k.reset:
	default:
	}
	k.reset <- period
	return nil
}

// Hand off the control reader only after the final PLAY response.
// TCP without periodic OPTIONS retains its synchronous read path.
func (c *Client) startKeepalive() error {
	k := &c.conn.keepalive
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed || c.conn.stopping.Load() {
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
		// Register under the same lock as Close's stopping transition.
		// No network calls or waits belong in this critical section.
		conn := c.conn
		conn.sessionMu.Lock()
		if conn.stopping.Load() {
			conn.sessionMu.Unlock()
			return net.ErrClosed
		}
		conn.readers.Add(1)
		conn.playback.Store(p)
		conn.sessionMu.Unlock()
		go func() {
			defer conn.readers.Done()
			p.run(&reader)
		}()
	}
	stop, done := make(chan struct{}), make(chan struct{})
	k.stop, k.done = stop, done
	reset := make(chan time.Duration, 1)
	k.reset, k.period = reset, period
	req := c.keepaliveRequest()
	timeout := keepaliveTimeout(c.RtspTimeout)
	// Snapshot the request configuration before returning from PLAY.
	writer := &Client{
		conn:       c.conn,
		Headers:    append([]string(nil), c.Headers...),
		DebugRtsp:  c.DebugRtsp,
		redirected: c.redirected,
		requestUri: c.requestUri,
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
			case period = <-reset:
				timer.Reset(period)
			case <-timer.C:
				writer.conn.wmu.Lock()
				// Stop may have interrupted a preceding RTCP write.
				select {
				case <-stop:
					writer.conn.wmu.Unlock()
					return
				case period = <-reset:
					writer.conn.wmu.Unlock()
					timer.Reset(period)
					continue
				default:
				}
				_, err := writer.writeRequestLocked(req, time.Now().Add(timeout), timerRequest)
				writer.conn.wmu.Unlock()
				if err != nil {
					// A partial request cannot be retried on this byte stream.
					writer.conn.Close()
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
		err = c.Close()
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
func (c *connWithTimeout) writeOptions(data []byte, deadline time.Time) error {
	k := &c.keepalive
	k.mu.Lock()
	if k.stop == nil || c.stopping.Load() || (c.ctx != nil && c.ctx.Err() != nil) {
		k.mu.Unlock()
		return nil
	}
	if err := c.SetWriteDeadline(deadline); err != nil {
		k.mu.Unlock()
		return err
	}
	// Cancellation may have installed an earlier deadline while we
	// were setting the normal one. Never start another OPTIONS after it.
	if c.ctx != nil && c.ctx.Err() != nil {
		k.mu.Unlock()
		return nil
	}
	k.writing = true
	k.mu.Unlock()
	n, err := c.Conn.Write(data)
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writing = false
	stopped := k.stop == nil || c.stopping.Load() || (c.ctx != nil && c.ctx.Err() != nil)
	if !stopped {
		c.SetWriteDeadline(time.Time{})
	}
	if n == 0 && stopped {
		return nil
	}
	if n < len(data) {
		if err == nil {
			err = io.ErrShortWrite
		}
		if n > 0 {
			// No subsequent request, including TEARDOWN, can complete this message.
			k.partialErr = err
			c.stopping.Store(true)
		}
	}
	return err
}

// A partial OPTIONS error takes precedence over a later closed-socket error.
func (c *connWithTimeout) partialOptionsError() error {
	k := &c.keepalive
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.partialErr
}
