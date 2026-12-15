package rtsp

import (
	"encoding/binary"
	"time"

	"github.com/pion/rtcp"
)

// Only the packet reader mutates clocks. A PLAY owns one timeline. The
// RTP-Info origin is PLAY time zero. Until a track has both kinds of
// anchor, align the sender clock by local time at the first RTP read.
type timeline struct {
	tracks    []trackClock // SDP order
	start     time.Time
	local     time.Duration // estimated PLAY time at start
	haveLocal bool
	ntp       uint64
	origin    time.Duration
	linked    bool
	received  uint64
}

type senderPoint struct {
	source, rtp uint32
	ntp         uint64
}

type trackClock struct {
	info     TrackSnapshot
	early    [4]senderPoint
	next     int
	current  *sourceClock
	previous uint32
	retired  bool
}

type sourceClock struct {
	id           uint32
	last         uint32
	ticks, rate  int64
	fallback     time.Duration
	hasInfo      bool
	info         time.Duration // position of first RTP relative to PLAY
	report       senderPoint
	reportAt     time.Duration
	emitted      bool
	high, offset time.Duration
}

func (c *Client) startTimeline(tracks []TrackSnapshot) {
	if !c.SyncAV {
		return
	}
	c.timeline = &timeline{tracks: make([]trackClock, len(c.streams))}
	for idx, i := range c.setupIdx {
		s := c.streams[i]
		if s.mp2t != nil {
			continue
		}
		s.resetAssembly()
		c.timeline.tracks[i].info = tracks[idx]
	}
	c.probed = nil
	c.probeTimes = nil
}

func (s *Stream) resetAssembly() {
	s.fuStarted = false
	s.fuBuffer = nil
	s.au = nil
	s.auKey = false
	s.aacPartial = aacFragmentState{}
	s.out = nil
}

func (l *timeline) reports(i int, data []byte) {
	packets, err := rtcp.Unmarshal(data)
	if err != nil {
		return
	}
	t := &l.tracks[i]
	for _, p := range packets {
		sr, ok := p.(*rtcp.SenderReport)
		if !ok || sr.NTPTime == 0 {
			continue
		}
		point := senderPoint{sr.SSRC, sr.RTPTime, sr.NTPTime}
		if s := t.current; s != nil && s.id == point.source {
			l.anchor(s, point)
		} else {
			t.early[t.next] = point
			t.next = (t.next + 1) % len(t.early)
		}
	}
}

// Project onto the nearest wrap without moving the media cursor.
func (s *sourceClock) at(ts uint32) time.Duration {
	n := s.ticks + int64(int32(ts-s.last))
	return time.Duration(n/s.rate)*time.Second + time.Duration(n%s.rate)*time.Second/time.Duration(s.rate)
}

// Subtract in 32.32 format before scaling. This also crosses an NTP era.
func ntpDelta(a, b uint64) time.Duration {
	d := int64(a - b)
	return time.Duration(d>>32)*time.Second + time.Duration(uint32(d))*time.Second/(1<<32)
}

func (l *timeline) anchor(s *sourceClock, p senderPoint) {
	at := s.at(p.rtp)
	if s.report.ntp != 0 {
		elapsed := ntpDelta(p.ntp, s.report.ntp)
		// Ignore stale reports and sender clock jumps.
		if elapsed <= 0 || (elapsed-(at-s.reportAt)).Abs() > time.Second {
			return
		}
	}
	if l.ntp == 0 {
		l.ntp = p.ntp
		l.origin = s.fallback + at
	}
	if !l.linked && s.hasInfo {
		l.origin = s.info + at - ntpDelta(p.ntp, l.ntp)
		l.linked = true
	}
	s.report, s.reportAt = p, at
}

func (c *Client) media(i int, p []byte) error {
	stream := c.streams[i]
	if l := c.timeline; l != nil && len(p) >= 12 {
		if stream.mp2t == nil && stream.timeScale() > 0 && !l.observe(i, stream, p, time.Now()) {
			return nil
		}
		l.received++
	}
	return stream.handleRtpPacket(p)
}

func (l *timeline) observe(i int, stream *Stream, p []byte, now time.Time) bool {
	t := &l.tracks[i]
	id := binary.BigEndian.Uint32(p[8:])
	ts := binary.BigEndian.Uint32(p[4:])
	s := t.current
	if s == nil || s.id != id {
		if t.retired && id == t.previous {
			return false
		}
		if s == nil && t.info.HasSeq && int16(binary.BigEndian.Uint16(p[2:])-t.info.Seq) < 0 {
			return false
		}
		if l.start.IsZero() {
			l.start = now
		}
		base := now.Sub(l.start)
		if s != nil {
			t.previous, t.retired = s.id, true
			stream.resetAssembly()
			base = max(base, s.high+s.offset-l.local)
		}
		s = &sourceClock{
			id: id, last: ts, rate: int64(stream.timeScale()),
			fallback: base, hasInfo: t.info.HasRTPTime,
		}
		if s.hasInfo {
			s.info = -s.at(t.info.RTPTime)
			if !l.haveLocal {
				l.local = s.info - base
				l.haveLocal = true
			}
		}
		t.current = s
		t.info = TrackSnapshot{}
		// The ring can wrap, so consume oldest first.
		for n := range t.early {
			point := t.early[(t.next+n)%len(t.early)]
			if point.ntp != 0 && point.source == id {
				l.anchor(s, point)
			}
		}
		clear(t.early[:])
		t.next = 0
	} else {
		s.ticks += int64(int32(ts - s.last))
		s.last = ts
	}
	return true
}

// Probe stores the unwrapped position, so reports seen during codec
// discovery can still align the first output without rewinding a cursor.
type frameTime struct {
	source *sourceClock
	pos    time.Duration
}

func (f frameTime) stamp(l *timeline) time.Duration {
	s := f.source
	target := s.fallback + l.local
	if s.hasInfo {
		target = s.info
	} else if s.report.ntp != 0 {
		target = l.origin + ntpDelta(s.report.ntp, l.ntp) - s.reportAt
		if !l.linked {
			target += l.local
		}
	}
	if !s.emitted {
		s.offset = target
		s.high = f.pos
		s.emitted = true
	} else if f.pos > s.high {
		// Slew by at most 5% of new media time. Reordered B pictures
		// consume no correction budget and keep their presentation order.
		step := (f.pos - s.high) / 20
		s.offset += max(-step, min(step, target-s.offset))
		s.high = f.pos
	}
	return f.pos + s.offset
}

// Control traffic must not restart the RTP inactivity timeout, including
// during codec discovery. Any accepted RTP fragment counts as progress.
type mediaBudget struct {
	deadline time.Time
	received uint64
}

func (b *mediaBudget) remaining(c *Client) time.Duration {
	if b.deadline.IsZero() || b.received != c.timeline.received {
		b.deadline = time.Now().Add(c.RtspTimeout)
		b.received = c.timeline.received
	}
	return time.Until(b.deadline)
}
