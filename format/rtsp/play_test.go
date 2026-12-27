package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPlayResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		udp    bool
		status int
	}{
		{"TCP/rejected", false, 455},
		{"UDP/rejected", true, 455},
		{"TCP/early", false, 200},
		{"UDP/early", true, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			c, err := DialTimeout("rtsp://"+ln.Addr().String()+"/live", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.TransportUDP = tc.udp
			c.RtspTimeout = time.Second
			server, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			go servePlayResponse(server, tc.status)
			_, err = c.Streams()
			if tc.status == 455 {
				if err == nil || !strings.Contains(err.Error(), "PLAY") || !strings.Contains(err.Error(), "455") || c.stage != stageSetupDone {
					t.Fatalf("expected PLAY 455 at setup stage, got %v at stage %d", err, c.stage)
				}
				if !tc.udp {
					return
				}
				// Retry on the same sockets without reading the rejected media.
				_, err = c.Streams()
			}
			if err != nil {
				t.Fatal(err)
			}
			// Keep both RTP packets and the RTCP report for normal routing.
			if !tc.udp && len(c.earlyBlocks) != 3 {
				t.Fatalf("queued %d interleaved blocks, want 3", len(c.earlyBlocks))
			}
			for i := byte(1); i <= 3; i++ {
				pkt, err := c.ReadPacket()
				if err != nil || len(pkt.Data) != 1 || pkt.Data[0] != i {
					t.Fatalf("packet %d: %x, %v", i, pkt.Data, err)
				}
			}
		})
	}
}

func servePlayResponse(conn net.Conn, status int) {
	r := textproto.NewReader(bufio.NewReader(conn))
	var media net.Conn
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		h, err := r.ReadMIMEHeader()
		if err != nil {
			return
		}
		seq := h.Get("CSeq")
		extra, body := "", ""
		switch strings.Fields(line)[0] {
		case "DESCRIBE":
			extra = "Content-Type: application/sdp\r\n"
			body = "v=0\r\nm=audio 0 RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=control:a\r\n"
		case "SETUP":
			tr := h.Get("Transport")
			extra = "Session: 42\r\nTransport: " + tr + "\r\n"
			if _, ports, ok := strings.Cut(tr, "client_port="); ok {
				port, _, _ := strings.Cut(ports, "-")
				media, err = net.Dial("udp", "127.0.0.1:"+port)
				if err != nil {
					return
				}
				defer media.Close()
			}
		case "PLAY":
			// A stale final response and a provisional response must not decide PLAY.
			stale := 200
			if status == 200 {
				stale = 455
			}
			fmt.Fprintf(conn, "RTSP/1.0 %d Stale\r\nCSeq: 1\r\n\r\nRTSP/1.0 100 Continue\r\nCSeq: %s\r\n\r\n", stale, seq)
			send := func(i byte) {
				p := []byte{0x80, 8, 0, i, 0, 0, 0, i, 0, 0, 0, 1, i}
				if media != nil {
					media.Write(p)
				} else {
					conn.Write(append([]byte{'$', 0, 0, 13}, p...))
				}
			}
			if status == 455 {
				send(99)
			} else {
				send(1)
				if media == nil {
					conn.Write([]byte{'$', 1, 0, 8, 0x80, 201, 0, 1, 0, 0, 0, 1})
				}
				send(2)
			}
			fmt.Fprintf(conn, "RTSP/1.0 %d Final\r\nCSeq: %s\r\n\r\n", status, seq)
			if status == 200 {
				send(3)
				return
			}
			status = 200
			continue
		}
		fmt.Fprintf(conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", seq, extra, len(body), body)
	}
}

func TestPlayProvisionalDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	conn := &connWithTimeout{Conn: client}
	c := &Client{conn: conn, brconn: bufio.NewReader(conn), RtspTimeout: 100 * time.Millisecond}
	go func() {
		r := textproto.NewReader(bufio.NewReader(server))
		if _, err := r.ReadLine(); err != nil {
			return
		}
		h, err := r.ReadMIMEHeader()
		if err != nil {
			return
		}
		for i := 0; i < 30; i++ {
			if _, err := fmt.Fprintf(server, "RTSP/1.0 100 Continue\r\nCSeq: %s\r\n\r\n", h.Get("CSeq")); err != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Fprintf(server, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", h.Get("CSeq"))
	}()
	if err := c.Play(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected PLAY timeout despite 1xx, got %v", err)
	}
}
