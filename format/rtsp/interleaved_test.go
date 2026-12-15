package rtsp

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"testing"
	"time"
)

func (*channelConn) SetReadDeadline(time.Time) error  { return nil }
func (*channelConn) SetWriteDeadline(time.Time) error { return nil }

type channelConn struct {
	net.Conn
	writes bytes.Buffer
}

func (c *channelConn) Write(p []byte) (int, error) { return c.writes.Write(p) }

func channelClient(transports ...string) (*Client, *bytes.Buffer, *bytes.Buffer) {
	c := testClient()
	c.stage = stageDescribeDone
	c.setupBase, _ = setupBaseURL("rtsp://cam/live", nil)
	conn := &channelConn{}
	c.conn = &connWithTimeout{Conn: conn}
	var in bytes.Buffer
	for i, tr := range transports {
		fmt.Fprintf(&in, "RTSP/1.0 200 OK\r\nCSeq: %d\r\nTransport: RTP/AVP/TCP;unicast%s\r\n\r\n", i+1, tr)
	}
	c.brconn = bufio.NewReader(&in)
	return c, &in, &conn.writes
}

func TestNegotiatedChannels(t *testing.T) {
	c, in, out := channelClient(";interleaved=4-5", "; Interleaved = 7-10")
	if err := c.Setup([]int{1, 0}); err != nil {
		t.Fatal(err)
	}
	rr := []byte{0x80, 201, 0, 1, 0, 0, 0, 1}
	for idx, ch := range []byte{5, 10} {
		out.Reset()
		if err := c.WriteRTCP(int8(idx), rr); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), append([]byte{'$', ch, 0, 8}, rr...)) {
			t.Errorf("track %d feedback %x", idx, out.Bytes())
		}
		feedback := append([]byte{'$', ch, 0, 8}, rr...)
		if _, si, ok := c.parseBlockHeader(feedback); !ok || si != c.setupIdx[idx] {
			t.Fatalf("RTCP channel %d resolved to stream %d, valid %v", ch, si, ok)
		}
		in.Write(feedback)
	}
	audio := block(2, pcmaPT, true, 1, 100, []byte{42})
	video := block(0, h264PT, true, 1, 100, []byte{0x65, 1, 2})
	video[1] = 7
	in.Write(audio)
	in.Write(video)
	for idx := range 2 {
		pkt, err := c.readPacket()
		if err != nil || int(pkt.Idx) != idx {
			t.Fatalf("want track %d, got %+v, %v", idx, pkt, err)
		}
	}
	audio[1] = 2
	if _, _, ok := c.parseBlockHeader(audio); ok {
		t.Fatal("accepted superseded channel")
	}
}

func TestSetupChannelValidation(t *testing.T) {
	for _, tr := range []string{"4-4", "256-1", "1-256", "4-x", "5-6", "6-4", "4", "7-", "255", "256", "1-2;interleaved=3-4", ""} {
		c, _, _ := channelClient(";interleaved=4-5", ";interleaved="+tr)
		if err := c.Setup([]int{0, 1}); err == nil {
			t.Errorf("accepted %q", tr)
		}
	}
	c, _, _ := channelClient("")
	if err := c.Setup([]int{1}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := c.parseBlockHeader(block(1, pcmaPT, true, 1, 100, []byte{42})); !ok {
		t.Fatal("lost requested pair")
	}
}

func TestChannelProposalAfterRemap(t *testing.T) {
	c, _, out := channelClient(";interleaved=2-3", "")
	if err := c.Setup([]int{0, 1}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("interleaved=4-5")) {
		t.Fatalf("requests: %s", out)
	}
	if _, _, ok := c.parseBlockHeader(block(2, pcmaPT, true, 1, 100, []byte{42})); !ok {
		t.Fatal("lost alternate proposal")
	}
}

func TestSingleInterleavedChannel(t *testing.T) {
	for _, tc := range []struct {
		first     string
		rtp, rtcp byte
	}{
		{"8-9", 0, 1},
		{"0-1", 4, 5},
		{"5-6", 4, 7},
		{"0-1", 254, 255},
	} {
		t.Run(fmt.Sprintf("%s_then_%d", tc.first, tc.rtp), func(t *testing.T) {
			c, in, out := channelClient(";interleaved="+tc.first, fmt.Sprintf(";interleaved=%d", tc.rtp))
			if err := c.Setup([]int{0, 1}); err != nil {
				t.Fatal(err)
			}
			rr := []byte{0x80, 201, 0, 1, 0, 0, 0, 1}
			frame := append([]byte{'$', tc.rtcp, 0, 8}, rr...)
			if _, si, ok := c.parseBlockHeader(frame); !ok || si != 1 {
				t.Fatalf("RTCP channel %d resolved to stream %d, valid %v", tc.rtcp, si, ok)
			}
			in.Write(frame)
			audio := block(1, pcmaPT, true, 1, 100, []byte{42})
			audio[1] = tc.rtp
			in.Write(audio)
			pkt, err := c.readPacket()
			if err != nil || pkt.Idx != 1 || !bytes.Equal(pkt.Data, []byte{42}) {
				t.Fatalf("read %+v, %v", pkt, err)
			}
			out.Reset()
			if err := c.WriteRTCP(pkt.Idx, rr); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.Bytes(), frame) {
				t.Fatalf("feedback %x, want %x", out.Bytes(), frame)
			}
		})
	}
}
