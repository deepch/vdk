package rtsp

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// All client copies, including the keepalive writer, share this state under authMu.
type clientAuth struct {
	basic                               string
	username, realm, nonce, opaque, ha1 string
	cnonce                              string
	nc                                  uint32
}

func (c *Client) sameOrigin(uri string) bool {
	if uri == c.requestUri || uri == "*" {
		return true
	}
	u, err := url.Parse(uri)
	if err != nil || u.User != nil || u.Opaque != "" {
		return false
	}
	if u.Host == "" {
		return !u.IsAbs()
	}
	base, err := url.Parse(c.requestUri)
	if err != nil || base.Host == "" {
		return false
	}
	if u.Scheme == "" {
		u.Scheme = base.Scheme
	}
	defaultRTSPPort(u)
	defaultRTSPPort(base)
	return u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host)
}

// Read one auth-param at a time. Only commas outside quoted strings separate
// parameters. Keep padding in unquoted camera nonces as well.
func authParams(s string) (map[string]string, bool) {
	params := make(map[string]string)
	for s = strings.TrimSpace(s); s != ""; {
		key, rest, ok := strings.Cut(s, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !ok || key == "" || strings.ContainsAny(key, " ,\t\"") {
			return nil, false
		}
		if _, exists := params[key]; exists {
			return nil, false
		}
		s = strings.TrimSpace(rest)
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			s = s[1:]
			for len(s) > 0 && s[0] != '"' {
				if s[0] == '\\' {
					s = s[1:]
					if len(s) == 0 {
						return nil, false
					}
				}
				b.WriteByte(s[0])
				s = s[1:]
			}
			if len(s) == 0 {
				return nil, false
			}
			params[key] = b.String()
			s = strings.TrimSpace(s[1:])
		} else {
			end := strings.IndexByte(s, ',')
			if end < 0 {
				end = len(s)
			}
			val := strings.TrimSpace(s[:end])
			if val == "" || strings.ContainsAny(val, " \t\"") {
				return nil, false
			}
			params[key] = val
			s = s[end:]
		}
		if s != "" {
			if s[0] != ',' {
				return nil, false
			}
			s = strings.TrimSpace(s[1:])
		}
	}
	return params, true
}

func (c *Client) handle401(res *Response) error {
	if c.url == nil || c.url.User == nil {
		return errors.New("rtsp: no username")
	}
	user := c.url.User.Username()
	pass, _ := c.url.User.Password()
	var basic bool
	for _, header := range res.Headers.Values("WWW-Authenticate") {
		i := strings.IndexAny(header, " \t")
		if i < 0 {
			continue
		}
		p, ok := authParams(header[i:])
		if !ok || p["realm"] == "" {
			continue
		}
		if strings.EqualFold(header[:i], "Basic") {
			basic = true
			continue
		}
		if !strings.EqualFold(header[:i], "Digest") || p["nonce"] == "" || strings.ContainsAny(user, "\r\n") {
			continue
		}
		if alg, set := p["algorithm"]; set && !strings.EqualFold(alg, "MD5") {
			continue
		}
		a := &clientAuth{username: user, realm: p["realm"], nonce: p["nonce"], opaque: p["opaque"], ha1: md5hash(user + ":" + p["realm"] + ":" + pass)}
		if qop, set := p["qop"]; set {
			supported := false
			for _, q := range strings.Split(qop, ",") {
				if strings.EqualFold(strings.TrimSpace(q), "auth") {
					supported = true
					break
				}
			}
			if !supported {
				continue
			}
			var random [16]byte
			rand.Read(random[:])
			a.cnonce = hex.EncodeToString(random[:])
		}
		c.conn.setAuth(a)
		return nil
	}
	if basic {
		c.conn.setAuth(&clientAuth{basic: base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))})
		return nil
	}
	return errors.New("rtsp: unsupported authentication challenge")
}

func (c *connWithTimeout) setAuth(a *clientAuth) {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	if old := c.auth; old != nil && old.nonce == a.nonce && old.realm == a.realm && old.cnonce != "" && a.cnonce != "" {
		a.nc, a.cnonce = old.nc, old.cnonce
	}
	c.auth = a
}

func authQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

func (c *connWithTimeout) authorization(req Request) string {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	a := c.auth
	if a == nil {
		return ""
	}
	if a.basic != "" {
		return "Basic " + a.basic
	}
	material := a.ha1 + ":" + a.nonce + ":"
	extra := ""
	if a.cnonce != "" {
		a.nc++
		nc := fmt.Sprintf("%08x", a.nc)
		material += nc + ":" + a.cnonce + ":auth:"
		extra = ", qop=auth, nc=" + nc + ", cnonce=" + authQuote(a.cnonce)
	}
	if a.opaque != "" {
		extra += ", opaque=" + authQuote(a.opaque)
	}
	response := md5hash(material + md5hash(req.Method+":"+req.Uri))
	return fmt.Sprintf(`Digest username=%s, realm=%s, nonce=%s, uri=%s, response="%s"%s`, authQuote(a.username), authQuote(a.realm), authQuote(a.nonce), authQuote(req.Uri), response, extra)
}
