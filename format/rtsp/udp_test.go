package rtsp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	udpTestSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	udpTestPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

// udpOnlyServer is an RTSP server that answers 461 to RTP over TCP and
// sends frames over UDP, like the encoder in RTSPtoWebRTC issue #195.
func udpOnlyServer(t *testing.T, frames int) (url string, setups chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	setups = make(chan string, 4)
	sdp := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=x\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n" +
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(udpTestSPS) + "," +
		base64.StdEncoding.EncodeToString(udpTestPPS) + "\r\na=control:track0\r\n"
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := textproto.NewReader(bufio.NewReader(c))
		var clientPort int
		for {
			line, err := r.ReadLine()
			if err != nil {
				return
			}
			if line == "" {
				continue
			}
			hdr, _ := r.ReadMIMEHeader()
			method := strings.Fields(line)[0]
			status, extra, body := "200 OK", "", ""
			switch method {
			case "DESCRIBE":
				extra, body = "Content-Type: application/sdp\r\n", sdp
			case "SETUP":
				tr := hdr.Get("Transport")
				setups <- tr
				if strings.Contains(tr, "TCP") {
					status = "461 Unsupported Transport"
					break
				}
				_, ports, _ := strings.Cut(tr, "client_port=")
				p, _, _ := strings.Cut(ports, "-")
				clientPort, _ = strconv.Atoi(p)
				extra = fmt.Sprintf("Session: 42;timeout=60\r\nTransport: RTP/AVP;unicast;client_port=%s;server_port=6970-6971\r\n", ports)
			case "PLAY":
				extra = "Session: 42\r\n"
			}
			fmt.Fprintf(c, "RTSP/1.0 %s\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", status, hdr.Get("Cseq"), extra, len(body), body)
			if method == "PLAY" {
				go sendUDP(clientPort, frames)
			}
		}
	}()
	return "rtsp://" + ln.Addr().String() + "/cam", setups
}

// sendUDP sends frames as RTP: each one an IDR in two FU-A fragments.
func sendUDP(port, frames int) {
	c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return
	}
	defer c.Close()
	seq := uint16(1)
	send := func(ts uint32, marker bool, payload []byte) {
		p := make([]byte, 12+len(payload))
		p[0], p[1] = 0x80, 96
		if marker {
			p[1] |= 0x80
		}
		binary.BigEndian.PutUint16(p[2:], seq)
		binary.BigEndian.PutUint32(p[4:], ts)
		copy(p[12:], payload)
		seq++
		c.Write(p)
	}
	for i := 0; i < frames; i++ {
		ts := uint32(i * 3600)
		send(ts, false, []byte{0x7c, 0x85, 0xaa, 0xbb}) // FU-A start, IDR
		send(ts, true, []byte{0x7c, 0x45, 0xcc})        // FU-A end
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUDPAfter461(t *testing.T) {
	url, setups := udpOnlyServer(t, 20)
	c, err := DialTimeout(url, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.RtspTimeout = 3 * time.Second
	defer c.Close()
	streams, err := c.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 1 {
		t.Fatalf("streams = %v", streams)
	}
	if tr := <-setups; !strings.Contains(tr, "RTP/AVP/TCP") {
		t.Fatalf("first SETUP %q, want TCP", tr)
	}
	if tr := <-setups; !strings.Contains(tr, "client_port=") {
		t.Fatalf("second SETUP %q, want UDP", tr)
	}
	want := []byte{0x65, 0xaa, 0xbb, 0xcc}
	for i := 0; i < 5; i++ {
		pkt, err := c.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if !pkt.IsKeyFrame || !bytes.Equal(pkt.Data[4:], want) {
			t.Fatalf("packet %d: key=%v %x", i, pkt.IsKeyFrame, pkt.Data)
		}
		if wantTime := time.Duration(i) * 40 * time.Millisecond; pkt.Time != wantTime {
			t.Fatalf("packet %d: time %v, want %v", i, pkt.Time, wantTime)
		}
	}
}

func TestUDPTimeout(t *testing.T) {
	url, _ := udpOnlyServer(t, 1) // one frame, then silence
	c, err := DialTimeout(url, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.RtspTimeout = 300 * time.Millisecond
	defer c.Close()
	if _, err := c.Streams(); err != nil {
		t.Fatal(err)
	}
	c.ReadPacket()
	if _, err := c.ReadPacket(); err == nil || !strings.Contains(err.Error(), "no RTP over UDP") {
		t.Fatalf("silent server: %v", err)
	}
}

// RTP from another host than the server is dropped.
func TestUDPDropsForeignSource(t *testing.T) {
	tr := newUDPTransport(net.IPv4(192, 0, 2, 1))
	rtp, rtcp, err := tr.listenPair()
	if err != nil {
		t.Fatal(err)
	}
	if port := rtp.LocalAddr().(*net.UDPAddr).Port; port%2 != 0 || rtcp.LocalAddr().(*net.UDPAddr).Port != port+1 {
		t.Fatalf("ports %v %v", rtp.LocalAddr(), rtcp.LocalAddr())
	}
	tr.start(0, rtp, rtcp, 0, 0)
	defer tr.close()
	c, _ := net.DialUDP("udp", nil, rtp.LocalAddr().(*net.UDPAddr))
	c.Write(make([]byte, 20))
	c.Close()
	if _, err := tr.next(200 * time.Millisecond); err == nil {
		t.Fatal("packet from a foreign host was accepted")
	}
}

func TestServerPorts(t *testing.T) {
	for in, want := range map[string][2]int{
		"RTP/AVP;unicast;client_port=5000-5001;server_port=6970-6971": {6970, 6971},
		"RTP/AVP;unicast;server_port=7000":                            {7000, 7001},
		"RTP/AVP;unicast":                                             {0, 0},
	} {
		if a, b := serverPorts(in); a != want[0] || b != want[1] {
			t.Errorf("%s: %d-%d", in, a, b)
		}
	}
	if ip := sourceIP("RTP/AVP;unicast;source=10.1.2.3;server_port=1-2"); !ip.Equal(net.IPv4(10, 1, 2, 3)) {
		t.Errorf("source = %v", ip)
	}
}
