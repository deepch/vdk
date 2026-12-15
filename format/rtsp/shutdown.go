package rtsp

import (
	"crypto/tls"
	"time"
)

const shutdownTimeout = time.Second

// Teardown sends at most one TEARDOWN for the current session. It leaves
// the transport open for Close. The active reader owns any server response.
func (self *Client) Teardown() error {
	return self.teardown(false)
}

func (self *Client) teardown(closing bool) error {
	c := self.conn
	if c == nil {
		return nil
	}
	// Snapshot the session and exclude later PLAY reader registrations in
	// one critical section. An explicit sessionless Teardown stays a no-op.
	c.sessionMu.Lock()
	id, uri := self.sessionTargetLocked()
	if closing || id != "" {
		c.stopping.Store(true)
	}
	c.sessionMu.Unlock()
	if id == "" {
		return nil
	}
	c.teardownOnce.Do(func() {
		if c.stopCancel != nil {
			c.stopCancel()
		}
		limit := shutdownTimeout
		if self.RtspTimeout > 0 && self.RtspTimeout < limit {
			limit = self.RtspTimeout
		}
		c.shutdownDeadline = time.Now().Add(limit)
		// Bound an in-flight write before waiting for the writer lock.
		if err := c.SetWriteDeadline(c.shutdownDeadline); err != nil {
			c.teardownErr = c.partialOptionsError()
			if c.teardownErr == nil {
				c.teardownErr = err
			}
			return
		}
		c.stopKeepalive(false)
		if err := c.partialOptionsError(); err != nil {
			c.teardownErr = err
			return
		}
		c.wmu.Lock()
		defer c.wmu.Unlock()
		// A racing writer may have installed its own deadline before seeing stopping.
		if err := c.SetWriteDeadline(c.shutdownDeadline); err != nil {
			c.teardownErr = err
			return
		}
		_, c.teardownErr = self.writeRequestLocked(Request{
			Method: "TEARDOWN",
			Uri:    uri,
			Header: []string{"Session: " + id},
		}, c.shutdownDeadline, finalRequest)
	})
	return c.teardownErr
}

// Close makes a best-effort Teardown and returns the transport close error.
// Call Teardown explicitly before Close to check the request write error.
func (self *Client) Close() error {
	if self.conn == nil {
		return nil
	}
	self.teardown(true)
	err := self.closeTransport(time.Time{})
	self.conn.readers.Wait()
	return err
}

// closeTransport also releases replaced connections without ending the
// session or waiting on a reader that may itself be handling a redirect.
func (self *Client) closeTransport(limit time.Time) error {
	c := self.conn
	c.closeOnce.Do(func() {
		c.stopping.Store(true)
		if tc, ok := c.Conn.(*tls.Conn); ok {
			// tls.Close installs its own deadline when writing close_notify.
			deadline := c.shutdownDeadline
			if deadline.IsZero() {
				deadline = time.Now().Add(shutdownTimeout)
			}
			if !limit.IsZero() && limit.Before(deadline) {
				deadline = limit
			}
			timer := time.AfterFunc(time.Until(deadline), func() { tc.NetConn().Close() })
			defer timer.Stop()
		}
		c.closeErr = c.stopKeepalive(true)
		if self.udp != nil {
			self.udp.close()
		}
	})
	return c.closeErr
}
