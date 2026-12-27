package rtsp

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

const rtcpTestSSRC = 0x0a0b0c0d

// rtcpServer is an RTSP server that streams H.264 over TCP or UDP and
// sends every RTCP packet it gets from the client on rtcps.
func rtcpServer(t *testing.T, udp bool) (url string, rtcps chan []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	rtcps = make(chan []byte, 16)
	sdp := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=x\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n" +
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(udpTestSPS) + "," +
		base64.StdEncoding.EncodeToString(udpTestPPS) + "\r\na=control:track0\r\n"
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		r := textproto.NewReader(br)
		var clientPort int
		for {
			if b, err := br.Peek(1); err != nil {
				return
			} else if b[0] == '$' {
				h := make([]byte, 4)
				io.ReadFull(br, h)
				p := make([]byte, binary.BigEndian.Uint16(h[2:]))
				if _, err := io.ReadFull(br, p); err != nil {
					return
				}
				if h[1] == 1 {
					rtcps <- p
				}
				continue
			}
			line, err := r.ReadLine()
			if err != nil {
				return
			}
			if line == "" {
				continue
			}
			hdr, _ := r.ReadMIMEHeader()
			method := strings.Fields(line)[0]
			extra, body := "", ""
			switch method {
			case "DESCRIBE":
				extra, body = "Content-Type: application/sdp\r\n", sdp
			case "SETUP":
				if !udp {
					extra = "Session: 42\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
					break
				}
				_, ports, _ := strings.Cut(hdr.Get("Transport"), "client_port=")
				p, _, _ := strings.Cut(ports, "-")
				clientPort, _ = strconv.Atoi(p)
				rc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					return
				}
				t.Cleanup(func() { rc.Close() })
				go func() {
					buf := make([]byte, 1500)
					for {
						n, err := rc.Read(buf)
						if err != nil {
							return
						}
						if buf[1] != 201 || n != 8 { // not the NAT opener
							rtcps <- append([]byte(nil), buf[:n]...)
						}
					}
				}()
				port := rc.LocalAddr().(*net.UDPAddr).Port
				extra = fmt.Sprintf("Session: 42\r\nTransport: RTP/AVP;unicast;client_port=%s;server_port=%d-%d\r\n", ports, port-1, port)
			case "PLAY":
				extra = "Session: 42\r\n"
			}
			fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", hdr.Get("Cseq"), extra, len(body), body)
			if method != "PLAY" {
				continue
			}
			if udp {
				go sendUDP(clientPort, 200)
				continue
			}
			for i := 0; i < 200; i++ {
				p := make([]byte, 4+12+3)
				p[0], p[1] = '$', 0
				binary.BigEndian.PutUint16(p[2:], 15)
				p[4], p[5] = 0x80, 96|0x80
				binary.BigEndian.PutUint16(p[6:], uint16(i))
				binary.BigEndian.PutUint32(p[8:], uint32(i*3600))
				binary.BigEndian.PutUint32(p[12:], rtcpTestSSRC)
				copy(p[16:], []byte{0x65, 0xaa, 0xbb})
				c.Write(p)
			}
		}
	}()
	return "rtsp://" + ln.Addr().String() + "/cam", rtcps
}

// #36: a PLI sent while ReadPacket runs in another goroutine reaches the
// server on the RTCP channel (TCP) or RTCP port (UDP).
func TestWritePacketRTCP(t *testing.T) {
	for _, udp := range []bool{false, true} {
		t.Run(map[bool]string{false: "tcp", true: "udp"}[udp], func(t *testing.T) {
			url, rtcps := rtcpServer(t, udp)
			c, err := DialTimeout(url, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			c.RtspTimeout = 3 * time.Second
			c.TransportUDP = udp
			if _, err = c.Streams(); err != nil {
				t.Fatal(err)
			}
			if _, err := c.ReadPacket(); err != nil {
				t.Fatal(err)
			}
			ssrc, ok := c.SSRC(0)
			if want := uint32(rtcpTestSSRC); !ok || (!udp && ssrc != want) {
				t.Fatalf("SSRC %x %v", ssrc, ok)
			}
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					select {
					case <-stop:
						return
					default:
					}
					if _, err := c.ReadPacket(); err != nil {
						return
					}
				}
			}()
			if err := c.WritePacketRTCP(0, &rtcp.PictureLossIndication{SenderSSRC: 1, MediaSSRC: ssrc}); err != nil {
				t.Fatal(err)
			}
			select {
			case p := <-rtcps:
				pkts, err := rtcp.Unmarshal(p)
				if err != nil {
					t.Fatal(err)
				}
				if pli, ok := pkts[0].(*rtcp.PictureLossIndication); !ok || pli.MediaSSRC != ssrc {
					t.Fatalf("got %v", pkts)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no RTCP at the server")
			}
			if err := c.WriteRTCP(1, []byte{0x80, 201, 0, 1, 0, 0, 0, 1}); err == nil {
				t.Fatal("no error for an unknown track")
			}
			if err := c.WriteRTCP(0, []byte{0, 1}); err == nil {
				t.Fatal("no error for a short packet")
			}
			close(stop)
			c.Close()
			<-done
		})
	}
}
