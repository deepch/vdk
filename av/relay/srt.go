package relay

import (
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/srt"
)

// SRT timeouts.
const (
	srtDialTimeout   = 3 * time.Second  // caller handshake
	srtListenTimeout = 30 * time.Second // listener: wait for a publisher, then dial again
	srtReadTimeout   = 10 * time.Second // no data, and the wait for codec data
)

// DialSRT connects with the vdk format/srt client: MPEG-TS over SRT, as a
// caller or, with mode=listener in the URL, as a listener that waits for
// a publisher. It returns once the codecs are known; video packets are
// whole access units. The srt client's rtspv2-style signals are mapped to
// SignalStop and SignalCodecUpdate.
func DialSRT(cfg Config) (Source, error) {
	timeout := srtDialTimeout
	if u, err := url.Parse(cfg.URL); err == nil {
		if m := u.Query().Get("mode"); m == srt.ModeListener || m == "server" {
			timeout = srtListenTimeout
		}
	}
	c, err := srt.Dial(srt.SRTClientOptions{
		URL:              cfg.URL,
		DialTimeout:      timeout,
		ReadWriteTimeout: srtReadTimeout,
		DisableAudio:     cfg.DisableAudio,
		Debug:            cfg.Debug,
	})
	if err != nil {
		// srt errors are already redacted.
		return nil, err
	}
	s := &srtSource{
		c:       c,
		packets: make(chan *av.Packet, 64),
		signals: make(chan int),
		done:    make(chan struct{}),
	}
	go s.read()
	return s, nil
}

// dialByScheme is the default Dialer: DialSRT for srt:// URLs, DialRTSP
// for everything else.
func dialByScheme(cfg Config) (Source, error) {
	if strings.HasPrefix(strings.ToLower(cfg.URL), "srt://") {
		return DialSRT(cfg)
	}
	return DialRTSP(cfg)
}

type srtSource struct {
	c       *srt.SRTClient
	packets chan *av.Packet
	signals chan int // unbuffered: a codec update reaches the hub before the packets after it
	done    chan struct{}
	once    sync.Once
}

func (s *srtSource) read() {
	for {
		select {
		case sig := <-s.c.Signals:
			if !s.forwardSignal(sig) {
				return
			}
		case pkt := <-s.c.OutgoingPacketQueue:
			// The client signals before it queues the packets that
			// follow a change: deliver pending signals first.
			for pending := true; pending; {
				select {
				case sig := <-s.c.Signals:
					if !s.forwardSignal(sig) {
						return
					}
				default:
					pending = false
				}
			}
			select {
			case s.packets <- pkt:
			case <-s.done:
				return
			}
		case <-s.done:
			return
		}
	}
}

// forwardSignal maps an srt signal; it returns false after the stop.
func (s *srtSource) forwardSignal(sig int) bool {
	switch sig {
	case srt.SignalCodecUpdate:
		sig = SignalCodecUpdate
	case srt.SignalStreamRTPStop:
		sig = SignalStop
	default:
		return true
	}
	select {
	case s.signals <- sig:
	case <-s.done:
		return false
	}
	return sig != SignalStop
}

func (s *srtSource) Codecs() []av.CodecData {
	codecs, _ := s.c.Streams()
	return codecs
}

func (s *srtSource) Packets() <-chan *av.Packet { return s.packets }
func (s *srtSource) Signals() <-chan int        { return s.signals }

func (s *srtSource) Close() {
	s.once.Do(func() {
		close(s.done)
		s.c.Close()
	})
}

var _ Source = (*srtSource)(nil)
