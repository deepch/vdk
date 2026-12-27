package rtspv2

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

var (
	testSPS  = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testSPS2 = []byte{0x67, 0x42, 0xc0, 0x1f, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS  = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

const testSSRC = 0x11223344

// fakeServer is the camera end of a net.Pipe: it answers the RTSP
// handshake, then hands the connection to play. requests gets every
// request line after PLAY that the server reads.
type fakeServer struct {
	conn net.Conn
	r    *textproto.Reader
}

func (s *fakeServer) readRequest() (method string, hdr textproto.MIMEHeader, err error) {
	line, err := s.r.ReadLine()
	if err != nil {
		return "", nil, err
	}
	hdr, err = s.r.ReadMIMEHeader()
	if err != nil {
		return "", nil, err
	}
	return strings.Fields(line)[0], hdr, nil
}

func (s *fakeServer) handshake() error {
	sdp := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=x\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n" +
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(testSPS) + "," +
		base64.StdEncoding.EncodeToString(testPPS) + "\r\na=control:track0\r\n"
	for {
		method, hdr, err := s.readRequest()
		if err != nil {
			return err
		}
		extra, body := "", ""
		switch method {
		case "DESCRIBE":
			extra, body = "Content-Type: application/sdp\r\n", sdp
		case "SETUP":
			extra = "Transport: " + hdr.Get("Transport") + "\r\nSession: 1234;timeout=60\r\n"
		}
		_, err = fmt.Fprintf(s.conn, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", hdr.Get("CSeq"), extra, len(body), body)
		if err != nil || method == "PLAY" {
			return err
		}
	}
}

// interleaved frames an RTP or RTCP packet for channel ch.
func interleaved(ch byte, pkt []byte) []byte {
	b := []byte{'$', ch, 0, 0}
	binary.BigEndian.PutUint16(b[2:], uint16(len(pkt)))
	return append(b, pkt...)
}

func rtpPacket(seq uint16, ts uint32, payload []byte) []byte {
	b := make([]byte, 12, 12+len(payload))
	b[0], b[1] = 0x80, 96|0x80
	binary.BigEndian.PutUint16(b[2:], seq)
	binary.BigEndian.PutUint32(b[4:], ts)
	binary.BigEndian.PutUint32(b[8:], testSSRC)
	return append(b, payload...)
}

func idrFrame(seq uint16) []byte {
	return interleaved(0, rtpPacket(seq, uint32(seq)*3000, []byte{0x65, 0x88, 0x84, 0x00, 0x33}))
}

// dialFake connects a client to a fake server that runs play after PLAY.
func dialFake(t *testing.T, play func(s *fakeServer)) *RTSPClient {
	t.Helper()
	cc, sc := net.Pipe()
	s := &fakeServer{conn: sc, r: textproto.NewReader(bufio.NewReader(sc))}
	go func() {
		defer sc.Close()
		if s.handshake() == nil {
			play(s)
		}
	}()
	client, err := DialWithConn(RTSPClientOptions{URL: "rtsp://127.0.0.1/live", ReadWriteTimeout: 2 * time.Second}, cc)
	if err != nil {
		cc.Close()
		t.Fatal(err)
	}
	return client
}

// streamGoroutines counts the client reader goroutines still alive.
func streamGoroutines() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), "rtspv2.(*RTSPClient).startStream")
}

func waitNoStreamGoroutine(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for streamGoroutines() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("startStream goroutine leaked after Close")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// closeWithin fails the test when Close takes longer than d.
func closeWithin(t *testing.T, client *RTSPClient, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		client.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("Close did not return within %v", d)
	}
}

// #121: the camera keeps sending media but does not read, so TEARDOWN
// cannot be written. The reader goroutine used to push the connection
// deadline forward on every packet, so the TEARDOWN write never timed out
// and Close hung.
func TestCloseServerNotReading(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	client := dialFake(t, func(s *fakeServer) {
		for seq := uint16(1); ; seq++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := s.conn.Write(idrFrame(seq)); err != nil {
				return
			}
		}
	})
	// Drain like an application would, until Close.
	go func() {
		for range client.OutgoingPacketQueue {
		}
	}()
	time.Sleep(100 * time.Millisecond)
	closeWithin(t, client, 3*time.Second)
	waitNoStreamGoroutine(t)
}

// #121: Close is safe to call twice, also from two goroutines.
func TestCloseTwice(t *testing.T) {
	teardown := make(chan struct{}, 2)
	client := dialFake(t, func(s *fakeServer) {
		for {
			method, _, err := s.readRequest()
			if err != nil {
				return
			}
			if method == "TEARDOWN" {
				teardown <- struct{}{}
			}
		}
	})
	done := make(chan struct{})
	go func() {
		client.Close()
		close(done)
	}()
	closeWithin(t, client, 3*time.Second)
	<-done
	closeWithin(t, client, time.Second)
	waitNoStreamGoroutine(t)
	select {
	case <-teardown:
	case <-time.After(time.Second):
		t.Fatal("no TEARDOWN sent")
	}
	if len(teardown) != 0 {
		t.Fatal("TEARDOWN sent twice")
	}
}

// #121: the application stopped reading Signals and the camera changes its
// SPS often. The reader goroutine used to block forever on the full
// Signals channel and leak after Close.
func TestCloseSignalsNotRead(t *testing.T) {
	client := dialFake(t, func(s *fakeServer) {
		for seq := uint16(1); seq < 400; seq++ {
			sps := testSPS
			if seq%2 == 0 {
				sps = testSPS2
			}
			if _, err := s.conn.Write(interleaved(0, rtpPacket(seq, 0, sps))); err != nil {
				return
			}
		}
		s.readRequest() // until the client closes
	})
	deadline := time.Now().Add(3 * time.Second)
	for len(client.Signals) < cap(client.Signals) {
		if time.Now().After(deadline) {
			t.Fatalf("Signals has %d of %d", len(client.Signals), cap(client.Signals))
		}
		time.Sleep(10 * time.Millisecond)
	}
	closeWithin(t, client, 3*time.Second)
	waitNoStreamGoroutine(t)
}

// #40: a server that closes the connection inside a frame stops the
// stream with an error that says so.
func TestServerClosesMidFrame(t *testing.T) {
	client := dialFake(t, func(s *fakeServer) {
		f := idrFrame(1)
		s.conn.Write(f)
		s.conn.Write(idrFrame(2)[:10])
	})
	defer client.Close()
	select {
	case sig := <-client.Signals:
		if sig != SignalStreamRTPStop {
			t.Fatalf("signal %d", sig)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no SignalStreamRTPStop")
	}
	err := client.Err()
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "server closed the connection") {
		t.Fatalf("Err() = %v", err)
	}
	t.Log(err)
	if len(client.OutgoingPacketQueue) != 1 {
		t.Fatalf("%d packets before the cut", len(client.OutgoingPacketQueue))
	}
}

// #40: garbage between frames, a frame whose middle is missing, short RTCP
// and keep-alive answers with a body do not stop the stream.
func TestResync(t *testing.T) {
	last := interleaved(0, rtpPacket(100, 300000, []byte{0x65, 0xab, 0xcd}))
	client := dialFake(t, func(s *fakeServer) {
		var b []byte
		b = append(b, idrFrame(1)...)
		b = append(b, "\x00\x01junk$\x07\xff\xff\x80"...)                                          // garbage with a stray '$'
		b = append(b, interleaved(1, []byte{0x80, 201, 0, 1, 0, 0, 0, 1})...)                      // empty receiver report, 8 bytes
		b = append(b, idrFrame(2)...)                                                              //
		b = append(b, "RTSP/1.0 200 OK\r\nCSeq: 9\r\ncontent-length: 6\r\n\r\n$\x00\x00\x40ab"...) // body with a '$'
		b = append(b, idrFrame(3)...)
		cut := interleaved(0, rtpPacket(4, 12000, bytes.Repeat([]byte{0x41}, 200)))
		b = append(b, cut[:40]...) // the rest of the frame is lost
		for seq := uint16(5); seq < 40; seq++ {
			b = append(b, idrFrame(seq)...)
		}
		b = append(b, last...)
		s.conn.Write(b)
		s.readRequest()
	})
	defer client.Close()
	var n int
	timeout := time.After(3 * time.Second)
	for {
		select {
		case pkt := <-client.OutgoingPacketQueue:
			n++
			if bytes.HasSuffix(pkt.Data, []byte{0xab, 0xcd}) {
				if n < 30 {
					t.Fatalf("only %d packets", n)
				}
				if err := client.Err(); err != nil {
					t.Fatal(err)
				}
				return
			}
		case sig := <-client.Signals:
			t.Fatalf("signal %d after %d packets: %v", sig, n, client.Err())
		case <-timeout:
			t.Fatalf("last packet not received, %d packets", n)
		}
	}
}

// readMessage reads a request or an interleaved frame from the client.
func (s *fakeServer) readMessage() (method string, frame []byte, err error) {
	b, err := s.r.R.Peek(1)
	if err != nil {
		return "", nil, err
	}
	if b[0] != '$' {
		method, _, err = s.readRequest()
		return method, nil, err
	}
	h := make([]byte, 4)
	if _, err = io.ReadFull(s.r.R, h); err != nil {
		return "", nil, err
	}
	frame = make([]byte, 4+int(binary.BigEndian.Uint16(h[2:])))
	copy(frame, h)
	_, err = io.ReadFull(s.r.R, frame[4:])
	return "", frame, err
}

// #36: PLIs written from several goroutines while requests are sent reach
// the server whole, on the RTCP channel of the track.
func TestWritePacketRTCP(t *testing.T) {
	const writers = 10
	type result struct {
		plis, plays int
		err         error
	}
	res := make(chan result, 1)
	client := dialFake(t, func(s *fakeServer) {
		s.conn.Write(idrFrame(1))
		var r result
		defer func() {
			res <- r
			for r.err == nil { // until the client closes
				_, _, r.err = s.readMessage()
			}
		}()
		for r.plis < writers || r.plays < writers {
			method, frame, err := s.readMessage()
			if err != nil {
				r.err = err
				return
			}
			if method == "PLAY" {
				r.plays++
			}
			if frame == nil {
				continue
			}
			if frame[1] != 1 {
				r.err = fmt.Errorf("RTCP on channel %d", frame[1])
				return
			}
			pkts, err := rtcp.Unmarshal(frame[4:])
			if err != nil {
				r.err = err
				return
			}
			pli, ok := pkts[0].(*rtcp.PictureLossIndication)
			if !ok || pli.MediaSSRC != testSSRC {
				r.err = fmt.Errorf("got %v", pkts)
				return
			}
			r.plis++
		}
	})
	defer client.Close()

	idx := client.videoIDX
	deadline := time.Now().Add(3 * time.Second)
	ssrc, ok := client.SSRC(idx)
	for !ok {
		if time.Now().After(deadline) {
			t.Fatal("no SSRC")
		}
		time.Sleep(10 * time.Millisecond)
		ssrc, ok = client.SSRC(idx)
	}
	if ssrc != testSSRC {
		t.Fatalf("SSRC %x", ssrc)
	}
	errs := make(chan error, 2*writers)
	for i := 0; i < writers; i++ {
		go func() {
			errs <- client.WritePacketRTCP(idx, &rtcp.PictureLossIndication{SenderSSRC: 1, MediaSSRC: ssrc})
		}()
		go func() { errs <- client.ChangeSpeed(1) }()
	}
	for i := 0; i < 2*writers; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	select {
	case r := <-res:
		if r.err != nil || r.plis != writers || r.plays != writers {
			t.Fatalf("server: %d PLI, %d PLAY, %v", r.plis, r.plays, r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not get every message")
	}

	if err := client.WriteRTCP(5, []byte{0x80, 201, 0, 1, 0, 0, 0, 1}); err == nil {
		t.Fatal("no error for an unknown track")
	}
	if err := client.WriteRTCP(idx, []byte{1, 2}); err == nil {
		t.Fatal("no error for a short packet")
	}
	client.Close()
	if err := client.WritePacketRTCP(idx, &rtcp.PictureLossIndication{MediaSSRC: ssrc}); !errors.Is(err, ErrClosed) {
		t.Fatalf("after Close: %v", err)
	}
	if !errors.Is(client.Err(), ErrClosed) {
		t.Fatalf("Err() after Close: %v", client.Err())
	}
}
