package rtsp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RTP over UDP (RFC 2326, section 12.39), used when the server refuses
// RTP over the RTSP connection with 461 Unsupported Transport, or when
// Client.TransportUDP is set.

// errTransportUnsupported is the server's 461 answer to a SETUP.
var errTransportUnsupported = errors.New("rtsp: 461 Unsupported Transport")

// A separate 2 MiB maximum prevents control traffic from displacing RTP.
const maxUDPReports = 32

// udpPacket is one RTP or RTCP datagram of a stream.
type udpPacket struct {
	stream int
	data   []byte
}

// udpTransport owns the RTP/RTCP sockets of every stream. It is shared by
// the copies HandleCodecDataChange makes of a Client.
type udpTransport struct {
	server     net.IP // packets from other hosts are dropped
	packets    chan udpPacket
	reports    chan udpPacket // optional, bounded independently of media
	errc       chan error     // control or RTP reader failed
	done       chan struct{}
	once       sync.Once
	wg         sync.WaitGroup
	conns      []*net.UDPConn
	rtpReaders []*net.UDPConn // also RTCP readers when reports are enabled
	retryPlay  bool

	mu   sync.Mutex
	rtcp map[int]rtcpPeer // stream index → where its RTCP goes
}

// rtcpPeer is the RTCP socket of a stream and the server's RTCP port.
type rtcpPeer struct {
	conn *net.UDPConn
	addr *net.UDPAddr
}

func newUDPTransport(server net.IP) *udpTransport {
	return &udpTransport{
		server:  server,
		packets: make(chan udpPacket, 1024),
		errc:    make(chan error, 1),
		done:    make(chan struct{}),
	}
}

// listenPair opens an RTP port (even) and the RTCP port above it.
func (t *udpTransport) listenPair() (rtp, rtcp *net.UDPConn, err error) {
	for i := 0; i < 32; i++ {
		if rtp, err = net.ListenUDP("udp", &net.UDPAddr{}); err != nil {
			return nil, nil, err
		}
		port := rtp.LocalAddr().(*net.UDPAddr).Port
		if port%2 == 0 && port < 65535 {
			if rtcp, err = net.ListenUDP("udp", &net.UDPAddr{Port: port + 1}); err == nil {
				t.conns = append(t.conns, rtp, rtcp)
				return rtp, rtcp, nil
			}
		}
		rtp.Close()
	}
	return nil, nil, fmt.Errorf("rtsp: no free UDP port pair: %w", err)
}

// start reads RTP of stream i from rtp and optionally queues RTCP. serverRTP and
// serverRTCP, when known, get one packet each so that a NAT in front of
// the client opens (as ffmpeg does).
func (t *udpTransport) start(i int, rtp, rtcp *net.UDPConn, serverRTP, serverRTCP int) {
	rtp.SetReadBuffer(4 << 20)
	if serverRTP > 0 {
		hdr := make([]byte, 12)
		hdr[0] = 0x80
		rtp.WriteToUDP(hdr, &net.UDPAddr{IP: t.server, Port: serverRTP})
	}
	if serverRTCP > 0 {
		rr := []byte{0x80, 201, 0, 1, 0, 0, 0, 0} // empty receiver report
		rtcp.WriteToUDP(rr, &net.UDPAddr{IP: t.server, Port: serverRTCP})
	}
	if serverRTCP > 0 {
		t.mu.Lock()
		if t.rtcp == nil {
			t.rtcp = map[int]rtcpPeer{}
		}
		t.rtcp[i] = rtcpPeer{conn: rtcp, addr: &net.UDPAddr{IP: t.server, Port: serverRTCP}}
		t.mu.Unlock()
	}
	t.rtpReaders = append(t.rtpReaders, rtp)
	if t.reports != nil {
		t.rtpReaders = append(t.rtpReaders, rtcp)
	}
	t.wg.Add(2)
	go t.read(i, rtp, true)
	go t.read(i, rtcp, false)
}

func (t *udpTransport) read(i int, c *net.UDPConn, isRTP bool) {
	defer t.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, from, err := c.ReadFromUDP(buf)
		if ne, ok := err.(net.Error); (isRTP || t.reports != nil) && ok && ne.Timeout() {
			// The retry interrupted this reader. Drain the socket before
			// placing a boundary in the same FIFO as the previous media.
			if err := discardRTP(c, buf); err != nil {
				t.fail(err)
				c.Close()
				return
			}
			select {
			case t.packets <- udpPacket{stream: -1}:
			case <-t.done:
				return
			}
			continue
		}
		if err != nil {
			if isRTP {
				t.fail(err)
				c.Close()
			}
			return // closed
		}
		if !from.IP.Equal(t.server) {
			continue
		}
		if !isRTP {
			// A full control queue must never stall media or renew an RTP timeout.
			if len(t.reports) < cap(t.reports) {
				select {
				case t.reports <- udpPacket{stream: i, data: append([]byte(nil), buf[:n]...)}:
				default:
				}
			}
			continue
		}
		select {
		case t.packets <- udpPacket{stream: i, data: append([]byte(nil), buf[:n]...)}:
		case <-t.done:
			return
		}
	}
}

// A short idle read marks an empty socket. Fail a retry if the rejected
// stream keeps sending, rather than forwarding stale media or waiting forever.
func discardRTP(c *net.UDPConn, buf []byte) error {
	defer c.SetReadDeadline(time.Time{})
	for i := 0; i < 4096; i++ {
		if err := c.SetReadDeadline(time.Now().Add(time.Millisecond)); err != nil {
			return err
		}
		if _, _, err := c.ReadFromUDP(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return nil
			}
			return err
		}
	}
	return fmt.Errorf("RTP still arriving after rejected PLAY")
}

// discardBeforePlay drains queued packets and synchronizes with each active
// reader before retrying PLAY. A channel-only drain can miss a datagram
// still in the socket or a reader blocked on a full queue.
func (t *udpTransport) discardBeforePlay(deadline time.Time) error {
	now := time.Now()
	for _, c := range t.rtpReaders {
		if err := c.SetReadDeadline(now); err != nil {
			return err
		}
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for pending := len(t.rtpReaders); pending > 0; {
		select {
		case <-timer.C:
			// A late boundary marker must never be treated as media on a later PLAY.
			t.close()
			return os.ErrDeadlineExceeded
		case p := <-t.packets:
			if p.stream < 0 {
				pending--
			}
		case err := <-t.errc:
			return err
		case <-t.done:
			return net.ErrClosed
		}
	}
	for n := len(t.reports); n > 0; n-- {
		<-t.reports
	}
	return nil
}

// writeRTCP sends an RTCP packet of stream i to the server's RTCP port.
func (t *udpTransport) writeRTCP(i int, data []byte) error {
	select {
	case <-t.done:
		return net.ErrClosed
	default:
	}
	t.mu.Lock()
	p, ok := t.rtcp[i]
	t.mu.Unlock()
	if !ok {
		return fmt.Errorf("rtsp: stream %d: server RTCP port unknown", i)
	}
	_, err := p.conn.WriteToUDP(data, p.addr)
	return err
}

// fail reports that the RTSP connection broke.
func (t *udpTransport) fail(err error) {
	select {
	case t.errc <- err:
	default:
	}
}

func (t *udpTransport) close() {
	t.once.Do(func() {
		close(t.done)
		for _, c := range t.conns {
			c.Close()
		}
	})
	t.wg.Wait()
}

type udpTimeout time.Duration

func (d udpTimeout) Error() string {
	return fmt.Sprintf("rtsp: no RTP over UDP for %v", time.Duration(d))
}

// next waits for an RTP packet. timeout 0 waits forever.
func (t *udpTransport) next(timeout time.Duration) (udpPacket, error) {
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case p := <-t.packets:
		return p, nil
	case err := <-t.errc:
		return udpPacket{}, err
	case <-expired:
		return udpPacket{}, udpTimeout(timeout)
	case <-t.done:
		return udpPacket{}, net.ErrClosed
	}
}

// serverPorts reads server_port=a-b from a SETUP answer's Transport.
func serverPorts(transport string) (rtp, rtcp int) {
	for _, f := range strings.Split(transport, ";") {
		v, ok := strings.CutPrefix(strings.TrimSpace(f), "server_port=")
		if !ok {
			continue
		}
		a, b, _ := strings.Cut(v, "-")
		rtp, _ = strconv.Atoi(a)
		rtcp, _ = strconv.Atoi(b)
		if rtcp == 0 && rtp > 0 {
			rtcp = rtp + 1
		}
	}
	return
}

// sourceIP reads source=addr from a SETUP answer's Transport: the host
// that sends the RTP, when it is not the RTSP server.
func sourceIP(transport string) net.IP {
	for _, f := range strings.Split(transport, ";") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(f), "source="); ok {
			return net.ParseIP(v)
		}
	}
	return nil
}

// validRTP is the check parseBlockHeader does for interleaved packets.
func (self *Stream) validRTP(p []byte) bool {
	return len(p) >= 12 && p[0]&0xc0 == 0x80 && int(p[1]&0x7f) == self.Sdp.PayloadType
}

// udpKeepAlive is the keep-alive period over UDP when none is set: the
// RTSP connection carries no media, so the session would time out.
const udpKeepAlive = 25 * time.Second
