package dvrip

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
)

// device is a fake DVR-IP camera. It answers login and claim with the
// given Ret codes, then sends media in chunks of chunk bytes and records
// every request it receives afterwards. With closeAfterMedia it closes
// the connection after the media instead.
type device struct {
	t               *testing.T
	ln              net.Listener
	loginRet        int
	media           []byte
	chunk           int
	closeAfterMedia bool
	reqs            chan message
}

func newDevice(t *testing.T, media []byte) *device {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return &device{t: t, ln: ln, loginRet: statusOK, media: media, chunk: 100, reqs: make(chan message, 100)}
}

func (d *device) url(path string) string {
	return "dvrip://user:secret@" + d.ln.Addr().String() + path
}

func (d *device) reply(conn net.Conn, msgID uint16, v interface{}) {
	b, err := marshalRequest(0x1b, 0, msgID, v)
	if err != nil {
		d.t.Error(err)
	}
	conn.Write(b)
}

func (d *device) data(conn net.Conn, msgID uint16, body []byte) {
	b := make([]byte, headerSize, headerSize+len(body))
	header{Session: 0x1b, MsgID: msgID, BodySize: uint32(len(body))}.marshal(b)
	conn.Write(append(b, body...))
}

func (d *device) serve() {
	conn, err := d.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	read := func() message {
		m, err := readMessage(conn, nil)
		if err != nil {
			d.t.Errorf("device: %v", err)
		}
		d.reqs <- m
		return m
	}

	if read().MsgID != msgLogin {
		d.t.Error("first message is not a login")
	}
	d.reply(conn, msgLogin+1, map[string]interface{}{"Ret": d.loginRet, "SessionID": "0x0000001B", "AliveInterval": 20})
	if d.loginRet != statusOK {
		return
	}
	if read().MsgID != msgMonitorClaim {
		d.t.Error("second message is not a claim")
	}
	d.reply(conn, msgMonitorClaim+1, map[string]interface{}{"Ret": 100, "SessionID": "0x0000001B"})
	if read().MsgID != msgMonitorStart {
		d.t.Error("third message is not a start")
	}
	d.reply(conn, msgMonitorStart+1, map[string]interface{}{"Ret": 100})
	for i, off := 0, 0; off < len(d.media); i++ {
		n := min(d.chunk, len(d.media)-off)
		d.data(conn, msgMonitorData, d.media[off:off+n])
		off += n
		if i == 3 {
			d.reply(conn, msgKeepAlive+1, map[string]interface{}{"Ret": 100})
		}
	}
	if d.closeAfterMedia {
		return
	}
	for {
		m, err := readMessage(conn, nil)
		if err != nil {
			close(d.reqs)
			return
		}
		d.reqs <- m
	}
}

func decode(t *testing.T, m message) map[string]interface{} {
	t.Helper()
	var v map[string]interface{}
	if err := unmarshalResponse(m.Body, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func testMedia() []byte {
	var b []byte
	b = append(b, iFrame(mediaH264, 25, annexB(testSPS, testPPS, []byte{0x65, 1, 2, 3}))...)
	b = append(b, audioFrame(mediaG711A, make([]byte, 320))...)
	b = append(b, pFrame(annexB([]byte{0x41, 4}))...)
	b = append(b, iFrame(mediaH264, 25, annexB(testSPS2, testPPS, []byte{0x65, 5}))...)
	return b
}

func TestClient(t *testing.T) {
	dev := newDevice(t, testMedia())
	go dev.serve()

	c, err := DialContext(context.Background(), dev.url("/Extra1?channel=2"), Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var _ av.DemuxCloser = c

	login := decode(t, <-dev.reqs)
	if login["UserName"] != "user" || login["PassWord"] != sofiaHash("secret") || login["LoginType"] != "DVRIP-WEB" {
		t.Errorf("login = %v", login)
	}
	claim := <-dev.reqs
	if claim.Session != 0x1b {
		t.Errorf("claim session = %#x", claim.Session)
	}
	op := decode(t, claim)["OPMonitor"].(map[string]interface{})
	param := op["Parameter"].(map[string]interface{})
	if op["Action"] != "Claim" || param["StreamType"] != "Extra1" || param["Channel"] != float64(2) {
		t.Errorf("claim = %v", op)
	}
	if start := decode(t, <-dev.reqs); start["OPMonitor"].(map[string]interface{})["Action"] != "Start" {
		t.Errorf("start = %v", start)
	}

	streams, err := c.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 2 || streams[0].Type() != av.H264 || streams[1].Type() != av.PCM_ALAW {
		t.Fatalf("streams = %v", streams)
	}

	c.lastAlive = time.Time{} // keepalive due

	want := []struct {
		idx int8
		key bool
	}{{0, true}, {1, false}, {0, false}}
	for i, w := range want {
		pkt, err := c.ReadPacket()
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if pkt.Idx != w.idx || pkt.IsKeyFrame != w.key {
			t.Errorf("packet %d = idx %d key %v, want %+v", i, pkt.Idx, pkt.IsKeyFrame, w)
		}
	}

	// The new SPS is a codec change; its key frame follows.
	if _, err = c.ReadPacket(); err != ErrCodecDataChange {
		t.Fatalf("err = %v, want ErrCodecDataChange", err)
	}
	if streams, _ = c.Streams(); streams[0].(av.VideoCodecData).Width() != 1280 {
		t.Errorf("new width = %d", streams[0].(av.VideoCodecData).Width())
	}
	if pkt, err := c.ReadPacket(); err != nil || !pkt.IsKeyFrame {
		t.Fatalf("after change: %+v, %v", pkt, err)
	}

	// The device closes after the media; the keepalive arrived first.
	if _, err = c.ReadPacket(); err == nil {
		t.Fatal("no error at end of stream")
	}
	ka := <-dev.reqs
	if ka.MsgID != msgKeepAlive || decode(t, ka)["SessionID"] != "0x0000001B" {
		t.Errorf("keepalive = %d %s", ka.MsgID, ka.Body)
	}

	if err := c.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	c.Close() // must not panic
}

func TestClientDisableAudio(t *testing.T) {
	dev := newDevice(t, testMedia())
	dev.chunk = 7
	go dev.serve()
	c, err := DialContext(context.Background(), dev.url(""), Options{DisableAudio: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	streams, err := c.Streams()
	if err != nil || len(streams) != 1 {
		t.Fatalf("streams = %v, %v", streams, err)
	}
	for i := 0; i < 2; i++ {
		if pkt, err := c.ReadPacket(); err != nil || pkt.Idx != videoIdx {
			t.Fatalf("packet %d = %+v, %v", i, pkt, err)
		}
	}
}

func TestClientLoginRejected(t *testing.T) {
	dev := newDevice(t, nil)
	dev.loginRet = 106
	go dev.serve()
	_, err := Dial(dev.url("/Main"))
	var se *StatusError
	if !errors.As(err, &se) || se.Ret != 106 {
		t.Fatalf("err = %v", err)
	}
}

func TestDialContextCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		// Accept and never answer.
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			time.Sleep(5 * time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = DialContext(ctx, "dvrip://"+ln.Addr().String(), Options{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("cancel took %v", time.Since(start))
	}
}

func TestReadTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			time.Sleep(5 * time.Second)
		}
	}()
	_, err = DialContext(context.Background(), "dvrip://"+ln.Addr().String(), Options{Timeout: 100 * time.Millisecond})
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("err = %v, want a timeout", err)
	}
}

func TestParseURL(t *testing.T) {
	for _, tc := range []struct {
		uri, host, user, pass, stream string
		channel                       int
	}{
		{"dvrip://10.0.0.1", "10.0.0.1:34567", "admin", "admin", "Main", 0},
		{"dvrip://u:p@10.0.0.1:1234/Extra1?channel=3", "10.0.0.1:1234", "u", "p", "Extra1", 3},
		{"dvrip://u:@10.0.0.1/Main", "10.0.0.1:34567", "u", "", "Main", 0},
		{"dvrip://u@10.0.0.1/", "10.0.0.1:34567", "u", "admin", "Main", 0},
		{"dvrip://u:a&amp;b@10.0.0.1/Main", "10.0.0.1:34567", "u", "a&b", "Main", 0},
	} {
		u, err := parseURL(tc.uri)
		if err != nil {
			t.Errorf("%s: %v", tc.uri, err)
			continue
		}
		c := &Client{}
		if err := c.setURL(u); err != nil {
			t.Errorf("%s: %v", tc.uri, err)
			continue
		}
		if u.Host != tc.host || c.user != tc.user || c.password != tc.pass || c.stream != tc.stream || c.channel != tc.channel {
			t.Errorf("%s: host %s user %s pass %s stream %s channel %d", tc.uri, u.Host, c.user, c.password, c.stream, c.channel)
		}
	}
	if _, err := parseURL("dvrip:///Main"); err == nil {
		t.Error("URL without host accepted")
	}
	u, _ := parseURL("dvrip://h/Main?channel=x")
	if err := (&Client{}).setURL(u); err == nil {
		t.Error("bad channel accepted")
	}
}

func TestReadPacketBeforeStreams(t *testing.T) {
	dev := newDevice(t, testMedia())
	go dev.serve()
	c, err := Dial(dev.url("/Main"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pkt, err := c.ReadPacket()
	if err != nil || !pkt.IsKeyFrame {
		t.Fatalf("first packet = %+v, %v", pkt, err)
	}
	if !c.probed {
		t.Error("ReadPacket did not probe")
	}
}
