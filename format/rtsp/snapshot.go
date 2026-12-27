package rtsp

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ResponseSnapshot identifies a successful foreground command. Date is
// the server's UTC time and does not adjust the RTP clock. HasDate is false for
// absent, repeated or invalid Date headers.
type ResponseSnapshot struct {
	Method  string
	CSeq    uint
	Date    time.Time
	HasDate bool
}

// TrackSnapshot describes one track in the last successful PLAY.
// Seq and RTPTime are the RTP-Info sequence number and timestamp in
// RTP clock ticks. Only a unique URL match to a SETUP target counts.
// SSRC is sampled from the last received RTP packet, as in Client.SSRC.
// Zero is valid for all three fields. A false Has flag means unavailable.
type TrackSnapshot struct {
	Seq                         uint16
	RTPTime                     uint32
	SSRC                        uint32
	HasSeq, HasRTPTime, HasSSRC bool
}

// SessionSnapshot contains the last accepted OPTIONS, DESCRIBE, SETUP or
// PLAY with a matching CSeq. Play is zero and Tracks nil before PLAY or
// after a new DESCRIBE or matched SETUP. Tracks use av.Packet.Idx order.
// Each PLAY replaces all RTP-Info values, even if the header is absent.
type SessionSnapshot struct {
	Last, Play ResponseSnapshot
	Tracks     []TrackSnapshot
}

// Only the foreground command path publishes. Codec-change copies share
// this stable handle even when the connection is replaced on redirect.
type snapshotStore struct{ atomic.Pointer[snapshotState] }
type snapshotState struct {
	SessionSnapshot
	sources []*atomic.Uint64
}

// Snapshot returns a caller-owned copy or false before a matched success
// on this connection. It is safe during handshake and packet reads. Each
// track's live SSRC is sampled independently of the response metadata.
func (c *Client) Snapshot() (SessionSnapshot, bool) { return c.snapshots.read() }

// Snapshot reports only a fully opened, validated session. It returns
// false during reconnect and after Close, without waiting for packet I/O.
func (r *ReconnectReader) Snapshot() (SessionSnapshot, bool) { return r.active.Load().read() }

func (s *snapshotStore) read() (SessionSnapshot, bool) {
	if s == nil {
		return SessionSnapshot{}, false
	}
	state := s.Load()
	if state == nil {
		return SessionSnapshot{}, false
	}
	out := state.SessionSnapshot
	out.Tracks = slices.Clone(out.Tracks)
	for i, src := range state.sources {
		if src != nil {
			v := src.Load()
			out.Tracks[i].SSRC, out.Tracks[i].HasSSRC = uint32(v), v != 0
		}
	}
	return out, true
}

// Call only after the method-specific waiter matched the request and
// validation succeeded. OPTIONS can return 401 without error and legacy
// SETUP may succeed without CSeq. Neither supplies snapshot metadata.
func (c *Client) recordResponse(method string, res Response) {
	if c.snapshots == nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		return
	}
	seq, err := res.cseq()
	if err != nil {
		return
	}
	next := new(snapshotState)
	if old := c.snapshots.Load(); method == "OPTIONS" && old != nil {
		*next = *old
	}
	next.Last = ResponseSnapshot{Method: method, CSeq: seq}
	if dates := res.Headers.Values("Date"); len(dates) == 1 {
		if d, e := http.ParseTime(dates[0]); e == nil {
			next.Last.Date, next.Last.HasDate = d.UTC(), true
		}
	}
	if method == "PLAY" {
		next.Play = next.Last
		next.Tracks = make([]TrackSnapshot, len(c.setupURIs))
		next.sources = make([]*atomic.Uint64, len(next.Tracks))
		for i := range next.Tracks {
			next.sources[i] = c.streams[c.setupIdx[i]].ssrc
		}
		c.readRTPInfo(res.Headers.Values("RTP-Info"), next.Tracks)
		c.startTimeline(next.Tracks)
	}
	c.snapshots.Store(next)
}

// Keep credentials, paths and opaque query tokens out of the public copy.
// Resolve relative URLs against the same base as media-level a=control.
func (c *Client) trackKey(raw string) string {
	if raw == "" || raw == "*" {
		return ""
	}
	resolved, err := c.setupBase.resolve(raw)
	if err != nil {
		return ""
	}
	u, err := url.Parse(resolved)
	if err != nil || u.Opaque != "" || u.Fragment != "" {
		return ""
	}
	defaultRTSPPort(u)
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

// A comma or semicolon in a query is literal until the entire SETUP
// target has been matched. Keep that suffix byte-exact, including escapes.
func (c *Client) trackParts(raw string) (key, tail string) {
	if i := strings.IndexAny(raw, ",;"); i >= 0 {
		raw, tail = raw[:i], raw[i:]
	}
	return c.trackKey(strings.TrimSpace(raw)), tail
}

type trackTarget struct {
	tail  string
	index int
}

func (c *Client) readRTPInfo(headers []string, tracks []TrackSnapshot) {
	if len(headers) == 0 {
		return
	}
	targets := make(map[string][]trackTarget, len(tracks))
	for i, uri := range c.setupURIs {
		key, tail := c.trackParts(uri)
		if key != "" {
			targets[key] = append(targets[key], trackTarget{tail, i})
		}
	}
	seen := make([]bool, len(tracks))
	for _, header := range headers {
		for header != "" {
			name, raw, ok := strings.Cut(header, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(name), "url") {
				_, header, _ = strings.Cut(header, ",")
				continue
			}
			key, tail := c.trackParts(raw)
			i, track, rest := matchRTPInfo(tail, targets[key])
			header = rest
			if i < 0 {
				continue
			}
			if seen[i] {
				track = TrackSnapshot{}
			}
			seen[i] = true
			tracks[i] = track
		}
	}
}

// Several targets can share a prefix. A suffix such as ";seq=8" could
// be either part of a longer URL or metadata for a shorter one. Skip
// all competing interpretations, including any embedded URL entries.
func matchRTPInfo(tail string, targets []trackTarget) (int, TrackSnapshot, string) {
	_, next, _ := strings.Cut(tail, ",")
	index := -1
	var track TrackSnapshot
	matched := false
	longest, selected := 0, 0
	for _, target := range targets {
		fields, ok := strings.CutPrefix(tail, target.tail)
		if !ok {
			continue
		}
		fields, rest, comma := strings.Cut(strings.TrimSpace(fields), ",")
		// Even a bare target before a malformed entry rules out using
		// part of its query as metadata for a shorter URL. Remember the
		// full boundary independently of which target we visit first.
		if fields != "" && fields[0] != ';' {
			continue
		}
		longest = max(longest, len(target.tail))
		if len(rest) < len(next) {
			next = rest
		}
		// A bare prefix before a literal comma in a longer query
		// contributes no fields and must not hide that longer match.
		if comma && fields == "" {
			name, _, found := strings.Cut(rest, "=")
			if !found || !strings.EqualFold(strings.TrimSpace(name), "url") {
				continue
			}
		}
		value, valid := parseRTPInfoFields(fields)
		if !valid {
			continue
		}
		if matched {
			index = -1
			continue
		}
		index, track, matched = target.index, value, true
		selected = len(target.tail)
	}
	if selected < longest {
		return -1, TrackSnapshot{}, next
	}
	return index, track, next
}

// Duplicate fields are ambiguous, including duplicates of a valid zero.
func parseRTPInfoFields(fields string) (TrackSnapshot, bool) {
	var track TrackSnapshot
	if fields == "" {
		return track, true
	}
	var haveSeq, haveTime bool
	for field := range strings.SplitSeq(fields[1:], ";") {
		name, value, _ := strings.Cut(field, "=")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(name)) {
		default:
			// An unknown suffix could be query data from another track.
			return TrackSnapshot{}, false
		case "seq":
			if n, err := strconv.ParseUint(value, 10, 16); err == nil && !haveSeq {
				track.Seq, track.HasSeq = uint16(n), true
			} else {
				track.Seq, track.HasSeq = 0, false
			}
			haveSeq = true
		case "rtptime":
			if n, err := strconv.ParseUint(value, 10, 32); err == nil && !haveTime {
				track.RTPTime, track.HasRTPTime = uint32(n), true
			} else {
				track.RTPTime, track.HasRTPTime = 0, false
			}
			haveTime = true
		}
	}
	return track, true
}
