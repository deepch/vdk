package rtsp

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// sessionTargetLocked snapshots the pair under conn.sessionMu.
func (c *Client) sessionTargetLocked() (id, uri string) {
	uri = c.conn.aggregateURI
	if uri == "" {
		uri = c.requestUri
	}
	return c.conn.session, uri
}

func (c *Client) sessionID() string {
	if c.conn == nil {
		return ""
	}
	c.conn.sessionMu.Lock()
	defer c.conn.sessionMu.Unlock()
	return c.conn.session
}

func (c *Client) updateSession(header string) {
	c.applySession(header, false)
}

// A later SETUP or PLAY can refine the timeout for the same session.
// Report whether the header supplied a valid timeout. A missing or
// malformed parameter leaves the last valid value intact.
func (c *Client) applySession(header string, matchedPlay bool) bool {
	id, params, _ := strings.Cut(header, ";")
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	conn := c.conn
	conn.sessionMu.Lock()
	defer conn.sessionMu.Unlock()
	if conn.stopping.Load() || (conn.session != "" && conn.session != id) {
		return false
	}
	// A matched repeat PLAY can only refine the already negotiated ID.
	if conn.sessionFrozen && (!matchedPlay || conn.session == "") {
		return false
	}
	conn.session = id
	for param := range strings.SplitSeq(params, ";") {
		key, value, ok := strings.Cut(param, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "timeout") {
			continue
		}
		seconds, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		if err == nil && seconds > 0 && seconds <= math.MaxInt64/uint64(time.Second) {
			conn.sessionTimeout = time.Duration(seconds) * time.Second
			return true
		}
	}
	return false
}

func (c *Client) keepAliveInterval() time.Duration {
	if c.RtpKeepAliveTimeout > 0 {
		return c.RtpKeepAliveTimeout
	}
	var interval time.Duration
	if c.conn != nil {
		c.conn.sessionMu.Lock()
		interval = c.conn.sessionTimeout / 2
		c.conn.sessionMu.Unlock()
	}
	if c.udp != nil && (interval == 0 || interval > udpKeepAlive) {
		return udpKeepAlive
	}
	return interval
}
