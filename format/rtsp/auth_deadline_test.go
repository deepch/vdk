package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// The SETUP fallback uses the control peer's IP to allocate UDP sockets.
type authDeadlinePipe struct{ net.Conn }

func (authDeadlinePipe) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 554}
}

func TestAuthCommandDeadline(t *testing.T) {
	const challenge = `Digest realm="cam", nonce="test", qop=auth`
	for _, mode := range []string{"401-461", "461-401", "play", "play-drain"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := net.Pipe()
				defer b.Close()
				c := testClient()
				c.url, _ = url.Parse("rtsp://user:pass@cam/live")
				c.requestUri = "rtsp://cam/live"
				c.conn = &connWithTimeout{Conn: authDeadlinePipe{a}}
				c.brconn = bufio.NewReader(c.conn)
				c.RtspTimeout = time.Second
				defer c.Close()
				c.stage = stageDescribeDone
				c.streams[0].Sdp.Control = "rtsp://cam/live/track"
				replies := []string{challengeReply(1, challenge)}
				want := uint(3)
				switch mode {
				case "401-461":
					replies = append(replies, handshakeReply(461, "2", "", ""))
				case "461-401":
					replies = []string{handshakeReply(461, "1", "", ""), challengeReply(2, challenge)}
				case "play":
					want = 2
				case "play-drain":
					want = 1
					if err := c.useUDP(); err != nil {
						t.Fatal(err)
					}
					// Model a reader that never posts its drain marker after the 401.
					rtp, _, err := c.udp.listenPair()
					if err != nil {
						t.Fatal(err)
					}
					c.udp.rtpReaders = []*net.UDPConn{rtp}
				}
				go func() {
					r := textproto.NewReader(bufio.NewReader(b))
					for _, reply := range replies {
						if _, err := r.ReadLine(); err != nil {
							return
						}
						if _, err := r.ReadMIMEHeader(); err != nil {
							return
						}
						time.Sleep(300 * time.Millisecond)
						if _, err := fmt.Fprint(b, reply); err != nil {
							return
						}
					}
					r.ReadLine()
					r.ReadMIMEHeader()
				}()
				start := time.Now()
				var err error
				if mode == "play" || mode == "play-drain" {
					err = c.Play()
				} else {
					err = c.Setup([]int{0})
				}
				if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != time.Second || c.conn.cseq != want {
					t.Fatalf("err=%v elapsed=%v CSeq=%d want %d", err, time.Since(start), c.conn.cseq, want)
				}
			})
		})
	}
}
