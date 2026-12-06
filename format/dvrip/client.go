package dvrip

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
)

const (
	DefaultDialTimeout = 5 * time.Second
	DefaultTimeout     = 10 * time.Second

	defaultUser          = "admin"
	defaultPassword      = "admin"
	defaultStream        = "Main"
	defaultAliveInterval = 20 * time.Second

	// probeDuration is how much video Streams reads looking for audio.
	probeDuration = time.Second
	// maxProbeFrames bounds the frames Streams reads looking for video.
	maxProbeFrames = 1000
	// maxSkippedMessages bounds the messages skipped waiting for a
	// response.
	maxSkippedMessages = 100
)

var (
	ErrNoVideo     = errors.New("dvrip: no supported video stream")
	errInterrupted = errors.New("dvrip: interrupted")
)

// Options configure a Client. The zero value is ready to use.
type Options struct {
	// DialTimeout bounds the TCP connect. Default DefaultDialTimeout.
	DialTimeout time.Duration
	// Timeout bounds every read and write. Default DefaultTimeout.
	Timeout time.Duration
	// DisableAudio drops audio frames; Streams returns video only.
	DisableAudio bool
	// SyncTime sets the device clock to the local time after login.
	SyncTime bool
}

// Client is a DVR-IP live stream. It implements av.DemuxCloser. Streams
// and ReadPacket must not be called concurrently; Close may be called
// from any goroutine.
//
// The URL is dvrip://user:password@host[:port]/stream[?channel=N]. The
// port defaults to 34567, the stream ("Main" or "Extra1") to Main, the
// channel to 0. Without a password in the URL the user and password
// default to admin/admin; "user:@host" logs in with an empty password.
type Client struct {
	conn net.Conn
	br   *bufio.Reader
	opts Options

	user, password string
	stream         string
	channel        int

	session       uint32
	seq           uint32
	aliveInterval time.Duration
	lastAlive     time.Time
	buf           []byte // message body buffer
	media         []byte // unread monitor data

	frames  *frameReader
	demux   demuxer
	probed  bool
	pending []av.Packet

	interrupted atomic.Bool // set when a context bound to the client is done

	closeOnce sync.Once
	closeErr  error
}

// Dial connects with default options.
func Dial(uri string) (*Client, error) {
	return DialContext(context.Background(), uri, Options{})
}

// DialTimeout connects with the given dial timeout.
func DialTimeout(uri string, timeout time.Duration) (*Client, error) {
	return DialContext(context.Background(), uri, Options{DialTimeout: timeout})
}

// DialContext connects, logs in and starts the stream. ctx bounds the
// connect and handshake only.
func DialContext(ctx context.Context, uri string, opts Options) (*Client, error) {
	u, err := parseURL(uri)
	if err != nil {
		return nil, err
	}
	timeout := opts.DialTimeout
	if timeout <= 0 {
		timeout = DefaultDialTimeout
	}
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	c, err := NewClient(ctx, conn, uri, opts)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

// NewClient runs the session over an existing connection, e.g. one made
// through a proxy. On error the caller closes conn.
func NewClient(ctx context.Context, conn net.Conn, uri string, opts Options) (*Client, error) {
	u, err := parseURL(uri)
	if err != nil {
		return nil, err
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	c := &Client{
		conn: conn,
		br:   bufio.NewReader(conn),
		opts: opts,
	}
	c.demux.disableAudio = opts.DisableAudio
	if err = c.setURL(u); err != nil {
		return nil, err
	}
	c.frames = newFrameReader(mediaReader{c})

	// Abort a blocked handshake when ctx is done.
	stop := c.interruptOn(ctx)
	err = c.handshake()
	if !stop() {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) handshake() error {
	if err := c.login(); err != nil {
		return err
	}
	if c.opts.SyncTime {
		if err := c.syncTime(); err != nil {
			return err
		}
	}
	return c.startMonitor()
}

func parseURL(uri string) (*url.URL, error) {
	u, err := url.Parse(html.UnescapeString(uri))
	if err != nil {
		return nil, err
	}
	if u.Host == "" {
		return nil, fmt.Errorf("dvrip: no host in %q", u.Redacted())
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), DefaultPort)
	}
	return u, nil
}

func (c *Client) setURL(u *url.URL) error {
	c.user, c.password = defaultUser, defaultPassword
	if u.User != nil {
		if name := u.User.Username(); name != "" {
			c.user = name
		}
		if pass, ok := u.User.Password(); ok {
			c.password = pass
		}
	}
	c.stream = strings.Trim(u.Path, "/")
	if c.stream == "" {
		c.stream = defaultStream
	}
	if s := u.Query().Get("channel"); s != "" {
		ch, err := strconv.Atoi(s)
		if err != nil || ch < 0 {
			return fmt.Errorf("dvrip: bad channel %q", s)
		}
		c.channel = ch
	}
	return nil
}

// interruptOn fails blocked and later reads and writes once ctx is done.
// The flag is checked after each deadline is set, so a deadline set
// concurrently cannot undo the interrupt. An interrupted client may have
// stopped mid-message and must be closed. stop reports false if ctx was
// already done.
func (c *Client) interruptOn(ctx context.Context) (stop func() bool) {
	return context.AfterFunc(ctx, func() {
		c.interrupted.Store(true)
		c.conn.SetDeadline(time.Unix(1, 0))
	})
}

// Close closes the connection. It is safe to call more than once.
func (c *Client) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.conn.Close() })
	return c.closeErr
}

// Streams returns the codec data, reading the start of the stream on
// the first call. Packets read meanwhile are returned by ReadPacket.
func (c *Client) Streams() ([]av.CodecData, error) {
	if err := c.probe(); err != nil {
		return nil, err
	}
	return c.demux.streams(), nil
}

// probe reads until there is video codec data and, unless audio is
// disabled, until audio is found or probeDuration of video was read.
func (c *Client) probe() error {
	if c.probed {
		return nil
	}
	var start time.Duration
	for n := 0; ; n++ {
		if d := &c.demux; d.started {
			if d.audio != nil || c.opts.DisableAudio || d.videoTime-start >= probeDuration {
				break
			}
		} else if n >= maxProbeFrames {
			return ErrNoVideo
		}
		f, err := c.frames.next()
		if err != nil {
			return err
		}
		pkt, ok := c.demux.handle(&f)
		if !ok {
			continue
		}
		if len(c.pending) == 0 {
			start = pkt.Time
		}
		c.pending = append(c.pending, pkt)
	}
	c.demux.endProbe()
	c.probed = true
	return nil
}

// ReadPacket returns the next packet.
func (c *Client) ReadPacket() (av.Packet, error) {
	if err := c.probe(); err != nil {
		return av.Packet{}, err
	}
	if len(c.pending) > 0 {
		pkt := c.pending[0]
		c.pending = c.pending[1:]
		return pkt, nil
	}
	for {
		f, err := c.frames.next()
		if err != nil {
			return av.Packet{}, err
		}
		pkt, ok := c.demux.handle(&f)
		if !ok {
			continue
		}
		if c.demux.changed {
			c.demux.changed = false
			c.pending = append(c.pending, pkt)
			return av.Packet{}, ErrCodecDataChange
		}
		return pkt, nil
	}
}

// mediaReader is the byte stream of monitor data messages.
type mediaReader struct{ c *Client }

func (m mediaReader) Read(p []byte) (int, error) {
	c := m.c
	for len(c.media) == 0 {
		if err := c.keepAlive(); err != nil {
			return 0, err
		}
		msg, err := c.recv()
		if err != nil {
			return 0, err
		}
		if msg.MsgID == msgMonitorData {
			c.media = msg.Body
		}
	}
	n := copy(p, c.media)
	c.media = c.media[n:]
	return n, nil
}

func (c *Client) recv() (message, error) {
	if err := c.conn.SetReadDeadline(time.Now().Add(c.opts.Timeout)); err != nil {
		return message{}, err
	}
	if c.interrupted.Load() {
		return message{}, errInterrupted
	}
	m, err := readMessage(c.br, c.buf)
	if cap(m.Body) > cap(c.buf) {
		c.buf = m.Body[:0]
	}
	return m, err
}

func (c *Client) send(msgID uint16, v interface{}) error {
	b, err := marshalRequest(c.session, c.seq, msgID, v)
	if err != nil {
		return err
	}
	if err = c.conn.SetWriteDeadline(time.Now().Add(c.opts.Timeout)); err != nil {
		return err
	}
	if c.interrupted.Load() {
		return errInterrupted
	}
	if _, err = c.conn.Write(b); err != nil {
		return err
	}
	c.seq++
	return nil
}

type response struct {
	Ret           int    `json:"Ret"`
	SessionID     string `json:"SessionID"`
	AliveInterval int    `json:"AliveInterval"`
}

// call sends a request and decodes its response, skipping unrelated
// messages.
func (c *Client) call(msgID uint16, req interface{}) (resp response, err error) {
	if err = c.send(msgID, req); err != nil {
		return
	}
	for i := 0; i < maxSkippedMessages; i++ {
		var m message
		if m, err = c.recv(); err != nil {
			return
		}
		if m.MsgID != msgID+1 {
			continue
		}
		if err = unmarshalResponse(m.Body, &resp); err != nil {
			return
		}
		err = checkRet(resp.Ret)
		return
	}
	return resp, fmt.Errorf("dvrip: no response to message %d", msgID)
}

func (c *Client) login() error {
	resp, err := c.call(msgLogin, map[string]string{
		"EncryptType": "MD5",
		"LoginType":   "DVRIP-WEB",
		"PassWord":    sofiaHash(c.password),
		"UserName":    c.user,
	})
	if err != nil {
		return err
	}
	session, err := strconv.ParseUint(resp.SessionID, 0, 32)
	if err != nil {
		return fmt.Errorf("dvrip: bad session ID %q", resp.SessionID)
	}
	c.session = uint32(session)
	c.aliveInterval = time.Duration(resp.AliveInterval) * time.Second
	if c.aliveInterval <= 0 {
		c.aliveInterval = defaultAliveInterval
	}
	c.lastAlive = time.Now()
	return nil
}

func (c *Client) syncTime() error {
	_, err := c.call(msgTimeSetting, map[string]interface{}{
		"Name":          "OPTimeSetting",
		"SessionID":     sessionString(c.session),
		"OPTimeSetting": time.Now().Format("2006-01-02 15:04:05"),
	})
	return err
}

func (c *Client) monitorRequest(action string) map[string]interface{} {
	return map[string]interface{}{
		"Name":      "OPMonitor",
		"SessionID": sessionString(c.session),
		"OPMonitor": map[string]interface{}{
			"Action": action,
			"Parameter": map[string]interface{}{
				"Channel":    c.channel,
				"CombinMode": "NONE",
				"StreamType": c.stream,
				"TransMode":  "TCP",
			},
		},
	}
}

// startMonitor claims the stream and starts it. Media follows as
// monitor data messages; the start response, if any, is skipped.
func (c *Client) startMonitor() error {
	if _, err := c.call(msgMonitorClaim, c.monitorRequest("Claim")); err != nil {
		return err
	}
	return c.send(msgMonitorStart, c.monitorRequest("Start"))
}

// keepAlive sends a keepalive when due. Its response is skipped with
// the other non-media messages.
func (c *Client) keepAlive() error {
	if time.Since(c.lastAlive) < c.aliveInterval {
		return nil
	}
	c.lastAlive = time.Now()
	return c.send(msgKeepAlive, map[string]string{
		"Name":      "KeepAlive",
		"SessionID": sessionString(c.session),
	})
}
