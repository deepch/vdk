package rtsp

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

func defaultRTSPPort(u *url.URL) {
	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		if u.Scheme == "rtsps" {
			u.Host += ":322"
		} else {
			u.Host += ":554"
		}
	}
}

// followRedirect replaces only the control connection before SETUP.
// The caller rebuilds its request so no stale URI or Session is replayed.
func (c *Client) followRedirect(res Response, hops int) error {
	if c.stage >= stageDescribeDone || c.url == nil {
		return errors.New("rtsp: unexpected redirect")
	}
	if hops >= 5 {
		return errors.New("rtsp: too many redirects")
	}
	locations := res.Headers.Values("Location")
	if len(locations) != 1 || locations[0] == "" || strings.ContainsAny(locations[0], " \t") {
		return errors.New("rtsp: invalid redirect location")
	}
	ref, err := url.Parse(locations[0])
	if err != nil || ref.User != nil || ref.Opaque != "" || (ref.IsAbs() && ref.Host == "") {
		return errors.New("rtsp: invalid redirect location")
	}
	u := c.url.ResolveReference(ref)
	u.Fragment = ""
	if u.Hostname() == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") || (c.url.Scheme == "rtsps" && u.Scheme != "rtsps") {
		return errors.New("rtsp: invalid redirect target")
	}
	defaultRTSPPort(u)
	same := u.Scheme == c.url.Scheme && strings.EqualFold(u.Host, c.url.Host)
	u.User = nil
	cfg := c.tlsConfig
	if !same && cfg != nil {
		cfg = cfg.Clone()
		cfg.ServerName = ""
		cfg.Certificates = nil
		cfg.GetClientCertificate = nil
		cfg.ClientSessionCache = nil
	}
	next, err := DialTLSTimeout(u.String(), c.dialTimeout, cfg)
	if err != nil {
		return err
	}

	// Retire the old transport without sending TEARDOWN to the redirector.
	old := c.conn
	c.closeTransport()
	old.wmu.Lock()
	defer old.wmu.Unlock()
	next.conn.cseq = old.cseq
	if same {
		next.url.User = c.url.User
	} else {
		// Custom headers may carry secrets under arbitrary names.
		c.Headers = nil
	}
	old.authMu.Lock()
	c.authHeaders = nil
	old.authMu.Unlock()
	c.session = ""
	c.sessionTimeout = 0
	c.sessionFrozen = false
	c.rtpKeepaliveTimer = time.Time{}
	c.conn, c.brconn = next.conn, next.brconn
	c.url, c.requestUri = next.url, next.requestUri
	c.tlsConfig = next.tlsConfig
	c.redirected = true
	return nil
}
