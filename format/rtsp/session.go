package rtsp

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// A later SETUP or PLAY can refine the timeout for the same session.
// A missing or malformed parameter leaves the last valid value intact.
func (c *Client) updateSession(header string) {
	id, params, _ := strings.Cut(header, ";")
	id = strings.TrimSpace(id)
	if id == "" || (c.session != "" && c.session != id) {
		return
	}
	c.session = id
	for param := range strings.SplitSeq(params, ";") {
		key, value, ok := strings.Cut(param, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "timeout") {
			continue
		}
		seconds, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		if err == nil && seconds > 0 && seconds <= math.MaxInt64/uint64(time.Second) {
			c.sessionTimeout = time.Duration(seconds) * time.Second
			return
		}
	}
}

func (c *Client) keepAliveInterval() time.Duration {
	if c.RtpKeepAliveTimeout > 0 {
		return c.RtpKeepAliveTimeout
	}
	interval := c.sessionTimeout / 2
	if c.udp != nil && (interval == 0 || interval > udpKeepAlive) {
		return udpKeepAlive
	}
	return interval
}
