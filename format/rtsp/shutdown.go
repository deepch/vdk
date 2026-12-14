package rtsp

import (
	"crypto/tls"
	"time"
)

const shutdownTimeout = time.Second

// Teardown sends at most one TEARDOWN for the current session. It leaves
// the transport open for Close. The active reader owns any server response.
func (self *Client) Teardown() error {
	c := self.conn
	if c == nil || self.session == "" {
		return nil
	}
	c.teardownOnce.Do(func() {
		limit := shutdownTimeout
		if self.RtspTimeout > 0 && self.RtspTimeout < limit {
			limit = self.RtspTimeout
		}
		c.shutdownDeadline = time.Now().Add(limit)
		c.stopping.Store(true)
		// Bound an in-flight write before waiting for the writer lock.
		if err := c.SetWriteDeadline(c.shutdownDeadline); err != nil {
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
			Uri:    self.requestUri,
			Header: []string{"Session: " + self.session},
		}, true)
	})
	return c.teardownErr
}

// Close makes a best-effort Teardown and returns the transport close error.
// Call Teardown explicitly before Close to check the request write error.
func (self *Client) Close() error {
	if self.conn == nil {
		return nil
	}
	self.Teardown()
	err := self.closeTransport()
	self.conn.readers.Wait()
	return err
}

// closeTransport also releases replaced connections without ending the
// session or waiting on a reader that may itself be handling a redirect.
func (self *Client) closeTransport() error {
	c := self.conn
	c.closeOnce.Do(func() {
		c.stopping.Store(true)
		if tc, ok := c.Conn.(*tls.Conn); ok {
			// tls.Close installs its own deadline when writing close_notify.
			deadline := c.shutdownDeadline
			if deadline.IsZero() {
				deadline = time.Now().Add(shutdownTimeout)
			}
			timer := time.AfterFunc(time.Until(deadline), func() { tc.NetConn().Close() })
			defer timer.Stop()
		}
		c.closeErr = c.Conn.Close()
		if self.udp != nil {
			self.udp.close()
		}
	})
	return c.closeErr
}
