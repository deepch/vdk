package rtsp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
)

var ErrCodecDataChange = fmt.Errorf("rtsp: codec data change, please call HandleCodecDataChange()")

// errUnsupportedCodec marks a stream whose codec cannot be depacketized.
var errUnsupportedCodec = fmt.Errorf("rtsp: unsupported codec")

var DebugRtp = false
var DebugRtsp = false
var SkipErrRtpBlock = false

const (
	stageOptionsDone = iota + 1
	stageDescribeDone
	stageSetupDone
	stageWaitCodecData
	stageCodecDataDone
)

type Client struct {
	DebugRtsp    bool
	DebugRtp     bool
	DisableAudio bool
	Headers      []string

	SkipErrRtpBlock bool

	RtspTimeout         time.Duration
	RtpTimeout          time.Duration
	RtpKeepAliveTimeout time.Duration // Positive values override the server Session timeout.

	// TransportUDP asks for RTP over UDP from the start. Without it the
	// client asks for RTP over the RTSP connection and switches to UDP
	// when the server answers 461 Unsupported Transport.
	TransportUDP bool
	udp          *udpTransport

	reconnect bool
	stage     int

	setupIdx []int
	setupMap []int
	channels []channelPair // indexed by SDP stream, immutable after TCP SETUP

	authHeaders func(method string) []string // guarded by conn.authMu

	dialTimeout time.Duration
	tlsConfig   *tls.Config
	redirected  bool
	url         *url.URL
	conn        *connWithTimeout
	// HandleCodecDataChange shares the connection and bitrate window.
	bitrate     *bitrateWindow
	brconn      *bufio.Reader
	earlyBlocks [][]byte
	requestUri  string
	setupBase   controlBase
	streams     []*Stream
	streamsintf []av.CodecData
	probed      []av.Packet
	body        io.Reader
}

type Request struct {
	Header []string
	Uri    string
	Method string
}

type Response struct {
	StatusCode    int
	Headers       textproto.MIMEHeader
	ContentLength int
	Body          []byte

	Block []byte
}

// Both synchronous PLAY and the playback reader require an unambiguous CSeq.
func (res *Response) cseq() (uint, error) {
	values := res.Headers.Values("CSeq")
	if len(values) != 1 {
		return 0, fmt.Errorf("expected one CSeq, got %d", len(values))
	}
	seq, err := strconv.ParseUint(values[0], 10, strconv.IntSize)
	return uint(seq), err
}

// DialTimeout connects to an rtsp:// or rtsps:// URL. For rtsps the
// server certificate is verified; use DialTLSTimeout for other settings.
func DialTimeout(uri string, timeout time.Duration) (self *Client, err error) {
	return DialTLSTimeout(uri, timeout, nil)
}

// DialTLSTimeout is DialTimeout with the TLS settings for rtsps:// URLs,
// e.g. InsecureSkipVerify for a camera with a self-signed certificate.
// A nil config verifies the certificate against the URL host.
func DialTLSTimeout(uri string, timeout time.Duration, config *tls.Config) (self *Client, err error) {
	return dialContext(context.Background(), uri, timeout, config)
}

func dialContext(ctx context.Context, uri string, timeout time.Duration, config *tls.Config) (self *Client, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var URL *url.URL
	if URL, err = url.Parse(uri); err != nil {
		return
	}
	secure := URL.Scheme == "rtsps"

	defaultRTSPPort(URL)
	if config != nil {
		config = config.Clone()
	}

	dialer := net.Dialer{Timeout: timeout}
	var conn net.Conn
	if conn, err = dialer.DialContext(ctx, "tcp", URL.Host); err != nil {
		return
	}
	if secure {
		if config == nil {
			config = &tls.Config{}
		}
		if config.ServerName == "" {
			config.ServerName = URL.Hostname()
		}
		tc := tls.Client(conn, config)
		if timeout > 0 {
			tc.SetDeadline(time.Now().Add(timeout))
		}
		if err = tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("rtsps: %w", err)
		}
		tc.SetDeadline(time.Time{})
		conn = tc
	}

	u2 := *URL
	u2.User = nil

	// Only reconnect sessions supply a cancellable context. Interrupt the
	// socket without racing Client.Close against SETUP's UDP allocation.
	connt := &connWithTimeout{Conn: conn, ctx: ctx}
	if ctx.Done() != nil {
		connt.watchCancellation()
	}

	self = &Client{
		dialTimeout:     timeout,
		tlsConfig:       config,
		conn:            connt,
		bitrate:         newBitrateWindow(),
		brconn:          bufio.NewReaderSize(connt, 256),
		url:             URL,
		requestUri:      u2.String(),
		DebugRtp:        DebugRtp,
		DebugRtsp:       DebugRtsp,
		SkipErrRtpBlock: SkipErrRtpBlock,
	}
	return
}

func Dial(uri string) (self *Client, err error) {
	return DialTimeout(uri, 0)
}

func (self *Client) allCodecDataReady() bool {
	for _, si := range self.setupIdx {
		stream := self.streams[si]
		if stream.CodecData == nil {
			return false
		}
	}
	return true
}

// Bound input even when RTP fragments never complete a frame. Keep the
// output local until all selected tracks are ready, in demux order.
func (self *Client) probe() error {
	deadline := time.Now().Add(10 * time.Second)
	if self.udp == nil && self.conn.playback.Load() == nil {
		self.conn.readLimit = deadline
		defer func() {
			self.conn.readLimit = time.Time{}
			self.conn.SetReadDeadline(time.Time{})
		}()
	}
	var packets []av.Packet
	remaining := 16 << 20
	for n := 0; !self.allCodecDataReady(); n++ {
		timeout := time.Until(deadline)
		if n >= 4096 || timeout <= 0 {
			return fmt.Errorf("rtsp: codec probe limit exceeded")
		}
		if self.RtspTimeout > 0 && self.RtspTimeout < timeout {
			timeout = self.RtspTimeout
		}
		pkt, ok, size, err := self.readOne(timeout)
		if err != nil {
			return err
		}
		remaining -= size
		if remaining < 0 {
			return fmt.Errorf("rtsp: codec probe byte limit exceeded")
		}
		if ok {
			packets = append(packets, pkt)
		}
	}
	self.probed = packets
	self.stage = stageCodecDataDone
	return nil
}

func (self *Client) prepare(stage int) (err error) {
	var waitIdle int
	for self.stage < stage {
		waitIdle++
		if waitIdle > 20 {
			return fmt.Errorf("codec not ready")
		}
		switch self.stage {
		case 0:
			if err = self.Options(); err != nil {
				return
			}
		case stageOptionsDone:
			if _, err = self.Describe(); err != nil {
				return
			}
		case stageDescribeDone:
			if err = self.SetupAll(); err != nil {
				return
			}

		case stageSetupDone:
			if err = self.Play(); err != nil {
				return
			}

		case stageWaitCodecData:
			if err = self.probe(); err != nil {
				return
			}
		}
	}
	return
}

func (self *Client) Streams() (streams []av.CodecData, err error) {
	if err = self.prepare(stageCodecDataDone); err != nil {
		return
	}
	for _, si := range self.setupIdx {
		stream := self.streams[si]
		streams = append(streams, stream.CodecData)
	}
	return
}

func (self *Client) WriteRequest(req Request) error {
	_, err := self.writeRequest(req)
	return err
}

func (self *Client) writeRequest(req Request) (uint, error) {
	c := self.conn
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.stopping.Load() {
		return 0, net.ErrClosed
	}
	return self.writeRequestLocked(req, self.RtspTimeout, foregroundRequest)
}

type requestKind uint8

const (
	foregroundRequest requestKind = iota
	manualRequest
	timerRequest
	finalRequest
)

func (self *Client) writeRequestLocked(req Request, timeout time.Duration, kind requestKind) (seq uint, err error) {
	c := self.conn
	c.cseq++
	seq = c.cseq
	p := c.playback.Load()
	if kind == foregroundRequest && p != nil {
		if err = p.register(seq); err != nil {
			return
		}
	}

	buf := &bytes.Buffer{}

	fmt.Fprintf(buf, "%s %s RTSP/1.0\r\n", req.Method, req.Uri)
	fmt.Fprintf(buf, "CSeq: %d\r\n", seq)

	// The UDP reader may publish a 401 challenge during shutdown.
	// Snapshot the function without holding authMu across callbacks or I/O.
	c.authMu.Lock()
	auth := self.authHeaders
	c.authMu.Unlock()
	if auth != nil {
		headers := auth(req.Method)
		for _, s := range headers {
			io.WriteString(buf, s)
			io.WriteString(buf, "\r\n")
		}
	}
	for _, s := range req.Header {
		io.WriteString(buf, s)
		io.WriteString(buf, "\r\n")
	}
	for _, s := range self.Headers {
		io.WriteString(buf, s)
		io.WriteString(buf, "\r\n")
	}
	io.WriteString(buf, "\r\n")

	bufout := buf.Bytes()

	if self.DebugRtsp && !self.redirected {
		fmt.Print("> ", string(bufout))
	}

	if kind == finalRequest {
		_, err = c.Conn.Write(bufout)
		return
	}
	if kind == timerRequest {
		return seq, c.writeOptions(bufout, timeout)
	}
	if _, err = c.write(bufout, timeout); err != nil && kind == foregroundRequest && p != nil {
		p.forget(seq)
	}
	return
}

type channelPair struct{ rtp, rtcp byte }

// channelStream resolves the wire ID independently of track order and parity.
func (self *Client) channelStream(id byte) (si int, rtcp bool, ok bool) {
	if self.channels == nil {
		return int(id) / 2, id%2 != 0, int(id)/2 < len(self.streams)
	}
	for i, p := range self.channels {
		if p == (channelPair{}) { // stream not set up
			continue
		}
		switch id {
		case p.rtp:
			return i, false, true
		case p.rtcp:
			return i, true, true
		}
	}
	return 0, false, false
}

func (self *Client) parseBlockHeader(h []byte) (length int, si int, valid bool) {
	length = int(h[2])<<8 + int(h[3])
	si, rtcp, ok := self.channelStream(h[1])
	if !ok {
		return
	}
	if !rtcp {
		if length < 8 {
			return
		}

		// V=2
		if h[4]&0xc0 != 0x80 {
			return
		}

		stream := self.streams[si]
		if int(h[5]&0x7f) != stream.Sdp.PayloadType {
			return
		}

		// The timestamp is not checked: a camera that resets its clock
		// mid-session would otherwise be skipped forever.
	}

	valid = true
	return
}

func (self *Client) parseHeaders(b []byte) (statusCode int, headers textproto.MIMEHeader, err error) {
	var line string
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(b)))
	if line, err = r.ReadLine(); err != nil {
		err = fmt.Errorf("rtsp: header invalid")
		return
	}

	if codes := strings.Split(line, " "); len(codes) >= 2 {
		if statusCode, err = strconv.Atoi(codes[1]); err != nil {
			err = fmt.Errorf("rtsp: header invalid: %s", err)
			return
		}
	}

	headers, _ = r.ReadMIMEHeader()
	return
}

func (self *Client) handleResp(res *Response) (err error) {
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		self.updateSession(res.Headers.Get("Session"))
	}
	if res.StatusCode == 401 {
		if err = self.handle401(res); err != nil {
			return
		}
	}
	return
}

func (self *Client) handle401(res *Response) (err error) {
	/*
		RTSP/1.0 401 Unauthorized
		CSeq: 2
		Date: Wed, May 04 2016 10:10:51 GMT
		WWW-Authenticate: Digest realm="LIVE555 Streaming Media", nonce="c633aaf8b83127633cbe98fac1d20d87"
	*/
	authval := res.Headers.Get("WWW-Authenticate")
	hdrval := strings.SplitN(authval, " ", 2)
	var realm, nonce string

	if len(hdrval) == 2 {
		for _, field := range strings.Split(hdrval[1], ",") {
			field = strings.Trim(field, ", ")
			if keyval := strings.Split(field, "="); len(keyval) == 2 {
				key := keyval[0]
				val := strings.Trim(keyval[1], `"`)
				switch key {
				case "realm":
					realm = val
				case "nonce":
					nonce = val
				}
			}
		}

		if realm != "" {
			var username string
			var password string

			if self.url.User == nil {
				err = fmt.Errorf("rtsp: no username")
				return
			}
			username = self.url.User.Username()
			password, _ = self.url.User.Password()

			auth := func(method string) []string {
				var headers []string
				if nonce == "" {
					headers = []string{
						fmt.Sprintf(`Authorization: Basic %s`, base64.StdEncoding.EncodeToString([]byte(username+":"+password))),
					}
				} else {
					hs1 := md5hash(username + ":" + realm + ":" + password)
					hs2 := md5hash(method + ":" + self.requestUri)
					response := md5hash(hs1 + ":" + nonce + ":" + hs2)
					headers = []string{fmt.Sprintf(
						`Authorization: Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
						username, realm, nonce, self.requestUri, response)}
				}
				return headers
			}
			self.conn.authMu.Lock()
			self.authHeaders = auth
			self.conn.authMu.Unlock()
		}
	}

	return
}

func (self *Client) findRTSP() (block []byte, data []byte, err error) {
	const (
		R = iota + 1
		T
		S
		Header
		Dollar
	)
	var _peek [8]byte
	peek := _peek[0:0]
	stat := 0

	for i := 0; ; i++ {
		var b byte
		if b, err = self.brconn.ReadByte(); err != nil {
			return
		}
		switch b {
		case 'R':
			if stat == 0 {
				stat = R
			}
		case 'T':
			if stat == R {
				stat = T
			}
		case 'S':
			if stat == T {
				stat = S
			}
		case 'P':
			if stat == S {
				stat = Header
			}
		case '$':
			if stat != Dollar {
				stat = Dollar
				peek = _peek[0:0]
			}
		default:
			if stat != Dollar {
				stat = 0
				peek = _peek[0:0]
			}
		}

		if false && self.DebugRtp {
			fmt.Println("rtsp: findRTSP", i, b)
		}

		if stat != 0 {
			peek = append(peek, b)
		}
		if stat == Header {
			data = peek
			return
		}

		if stat == Dollar && len(peek) >= 12 {
			if self.DebugRtp {
				fmt.Println("rtsp: dollar at", i, len(peek))
			}
			if blocklen, _, ok := self.parseBlockHeader(peek); ok {
				left := blocklen + 4 - len(peek)
				if left >= 0 {
					block = append(peek, make([]byte, left)...)
					if _, err = io.ReadFull(self.brconn, block[len(peek):]); err != nil {
						return
					}
					return
				} else {
					fmt.Println("Left < 0 ", blocklen, len(peek), left)
				}
			}
			stat = 0
			peek = _peek[0:0]
		}
	}

	return
}

func (self *Client) readLFLF() (block []byte, data []byte, err error) {
	const (
		LF = iota + 1
		LFLF
	)
	peek := []byte{}
	stat := 0
	dollarpos := -1
	lpos := 0
	pos := 0

	for {
		var b byte
		if b, err = self.brconn.ReadByte(); err != nil {
			return
		}
		switch b {
		case '\n':
			if stat == 0 {
				stat = LF
				lpos = pos
			} else if stat == LF {
				if pos-lpos <= 2 {
					stat = LFLF
				} else {
					lpos = pos
				}
			}
		case '$':
			dollarpos = pos
		}
		peek = append(peek, b)

		if stat == LFLF {
			data = peek
			return
		} else if dollarpos != -1 && dollarpos-pos >= 12 {
			hdrlen := dollarpos - pos
			start := len(peek) - hdrlen
			if blocklen, _, ok := self.parseBlockHeader(peek[start:]); ok {
				block = append(peek[start:], make([]byte, blocklen+4-hdrlen)...)
				if _, err = io.ReadFull(self.brconn, block[hdrlen:]); err != nil {
					return
				}
				return
			}
			dollarpos = -1
		}

		pos++
	}

	return
}

func (self *Client) readResp(b []byte) (res Response, err error) {
	if res.StatusCode, res.Headers, err = self.parseHeaders(b); err != nil {
		return
	}
	res.ContentLength, _ = strconv.Atoi(res.Headers.Get("Content-Length"))
	if res.ContentLength > 0 {
		res.Body = make([]byte, res.ContentLength)
		if _, err = io.ReadFull(self.brconn, res.Body); err != nil {
			return
		}
	}
	return
}

func (self *Client) poll() (res Response, err error) {
	res, err = self.pollRaw()
	if err == nil && res.Block == nil && !self.conn.stopping.Load() {
		err = self.handleResp(&res)
	}
	return
}

// pollRaw reads one message without applying response side effects.
func (self *Client) pollRaw() (res Response, err error) {
	if p := self.conn.playback.Load(); p != nil {
		return p.response(0, self.RtspTimeout)
	}
	return self.readWire()
}

func (self *Client) readWire() (res Response, err error) {
	var block []byte
	var rtsp []byte
	var headers []byte

	self.conn.Timeout = self.RtspTimeout
	for {
		if block, rtsp, err = self.findRTSP(); err != nil {
			return
		}
		if len(block) > 0 {
			res.Block = block
			return
		} else {
			if block, headers, err = self.readLFLF(); err != nil {
				return
			}
			if len(block) > 0 {
				res.Block = block
				return
			}
			if res, err = self.readResp(append(rtsp, headers...)); err != nil {
				return
			}
		}
		return
	}

	return
}

func (self *Client) ReadResponse() (res Response, err error) {
	for {
		if res, err = self.poll(); err != nil {
			return
		}
		if res.StatusCode > 0 {
			return
		}
	}
	return
}

// SetupAll sets up every stream the client can depacketize, without
// audio when DisableAudio is set. Unsupported streams are skipped: their
// codec data would never become ready.
func (self *Client) SetupAll() (err error) {
	idx := self.setupIndexes()
	if len(idx) == 0 {
		return fmt.Errorf("rtsp: no supported stream")
	}
	return self.Setup(idx)
}

// setupIndexes returns the streams SetupAll sets up.
func (self *Client) setupIndexes() []int {
	idx := []int{}
	for i, stream := range self.streams {
		if stream.unsupported {
			continue
		}
		if self.DisableAudio && stream.isAudio() {
			continue
		}
		idx = append(idx, i)
	}
	return idx
}

func (self *Stream) isAudio() bool {
	if self.CodecData != nil {
		return self.CodecData.Type().IsAudio()
	}
	if self.Sdp.Type != 0 {
		return self.Sdp.Type.IsAudio()
	}
	// Static payload types without an rtpmap: 0 PCMU, 8 PCMA.
	return self.Sdp.PayloadType == 0 || self.Sdp.PayloadType == 8
}

func (self *Client) Setup(idx []int) (err error) {
	if err = self.prepare(stageDescribeDone); err != nil {
		return
	}

	// AAC has no in-band fallback. Validate only selected tracks before SETUP.
	for _, si := range idx {
		if err := self.streams[si].aacConfigErr; err != nil {
			return err
		}
	}
	self.setupMap = make([]int, len(self.streams))
	for i := range self.setupMap {
		self.setupMap[i] = -1
	}
	self.setupIdx = idx
	self.channels = make([]channelPair, len(self.streams))

	for i, si := range idx {
		self.setupMap[si] = i

		control := self.streams[si].Sdp.Control
		ref, parseErr := url.Parse(control)
		if parseErr != nil {
			return fmt.Errorf("rtsp: invalid control URI: %w", parseErr)
		}
		uri := control
		if !ref.IsAbs() {
			uri = self.setupBase.resolve(ref)
		}
		err = self.setupStream(si, uri)
		if errors.Is(err, errTransportUnsupported) && i == 0 && self.udp == nil {
			// The server wants RTP over UDP (issue RTSPtoWebRTC#195).
			if err = self.useUDP(); err != nil {
				return
			}
			err = self.setupStream(si, uri)
		}
		if err != nil {
			return
		}
	}

	if self.stage == stageDescribeDone {
		self.stage = stageSetupDone
	}
	return
}

// useUDP switches the session to RTP over UDP.
func (self *Client) useUDP() error {
	host, _, err := net.SplitHostPort(self.conn.RemoteAddr().String())
	if err != nil {
		return err
	}
	self.udp = newUDPTransport(net.ParseIP(host))
	return nil
}

// setupStream sends SETUP for stream si over TCP or UDP.
func (self *Client) setupStream(si int, uri string) (err error) {
	if self.TransportUDP && self.udp == nil {
		if err = self.useUDP(); err != nil {
			return
		}
	}
	req := Request{Method: "SETUP", Uri: uri}
	var rtp, rtcp *net.UDPConn
	var pair channelPair
	if self.udp != nil {
		if rtp, rtcp, err = self.udp.listenPair(); err != nil {
			return
		}
		port := rtp.LocalAddr().(*net.UDPAddr).Port
		req.Header = append(req.Header, fmt.Sprintf("Transport: RTP/AVP;unicast;client_port=%d-%d", port, port+1))
	} else {
		pair, err = self.freeChannelPair(si)
		if err != nil {
			return
		}
		req.Header = append(req.Header, fmt.Sprintf("Transport: RTP/AVP/TCP;unicast;interleaved=%d-%d", pair.rtp, pair.rtcp))
	}
	if id := self.sessionID(); id != "" {
		req.Header = append(req.Header, "Session: "+id)
	}
	seq, err := self.writeRequest(req)
	if err != nil {
		return err
	}
	res, err := self.waitSetup(seq)
	if err != nil {
		return err
	}
	if res.StatusCode == 461 {
		return errTransportUnsupported
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if err := self.handleResp(&res); err != nil {
			return err
		}
		return fmt.Errorf("rtsp: SETUP %s: status %d", uri, res.StatusCode)
	}
	if self.udp != nil {
		transport := res.Headers.Get("Transport")
		if ip := sourceIP(transport); ip != nil {
			self.udp.server = ip
		}
		serverRTP, serverRTCP := serverPorts(transport)
		self.udp.start(si, rtp, rtcp, serverRTP, serverRTCP)
	} else if err := self.bindChannels(si, pair, res.Headers.Get("Transport")); err != nil {
		return err
	}
	// Only an accepted transport can establish or update the session.
	return self.handleResp(&res)
}

// waitSetup defers response side effects until transport validation.
// Some devices omit CSeq on SETUP. Accept that legacy response when
// the single outstanding request cannot be contradicted by a CSeq.
func (self *Client) waitSetup(seq uint) (Response, error) {
	if p := self.conn.playback.Load(); p != nil {
		return p.response(seq, self.RtspTimeout)
	}
	if self.RtspTimeout > 0 {
		self.conn.readLimit = time.Now().Add(self.RtspTimeout)
		defer func() {
			self.conn.readLimit = time.Time{}
			self.conn.SetReadDeadline(time.Time{})
		}()
	}
	for {
		if d := self.conn.readLimit; !d.IsZero() && !time.Now().Before(d) {
			return Response{}, fmt.Errorf("rtsp: SETUP: %w", os.ErrDeadlineExceeded)
		}
		res, err := self.pollRaw()
		if err != nil {
			return Response{}, fmt.Errorf("rtsp: SETUP: %w", err)
		}
		if len(res.Block) > 0 || (res.StatusCode >= 100 && res.StatusCode < 200) {
			continue
		}
		if values := res.Headers.Values("CSeq"); len(values) != 0 {
			got, err := strconv.ParseUint(values[0], 10, 64)
			if err != nil || len(values) != 1 {
				return Response{}, fmt.Errorf("rtsp: SETUP: invalid CSeq")
			}
			if got != uint64(seq) {
				continue
			}
		}
		return res, nil
	}
}

func (self *Client) freeChannelPair(si int) (channelPair, error) {
	// An earlier SETUP may have taken this stream's preferred pair.
	for n := range 128 {
		id := byte((si + n) * 2)
		_, _, rtpUsed := self.channelStream(id)
		_, _, rtcpUsed := self.channelStream(id + 1)
		if !rtpUsed && !rtcpUsed {
			return channelPair{id, id + 1}, nil
		}
	}

	return channelPair{}, fmt.Errorf("rtsp: no free interleaved channel pair")
}

// Keep the proposed pair if the server omits interleaved.
func (self *Client) bindChannels(si int, pair channelPair, transport string) error {
	found := false
	for _, param := range strings.Split(transport, ";") {
		key, value, _ := strings.Cut(param, "=")
		if !strings.EqualFold(strings.TrimSpace(key), "interleaved") {
			continue
		}
		a, b, explicit := strings.Cut(value, "-")
		r, errR := strconv.ParseUint(strings.TrimSpace(a), 10, 8)
		if errR != nil {
			return fmt.Errorf("rtsp: invalid interleaved channels %q", value)
		}
		var c uint64
		if explicit {
			var err error
			c, err = strconv.ParseUint(strings.TrimSpace(b), 10, 8)
			if err != nil || r == c {
				return fmt.Errorf("rtsp: invalid interleaved channels %q", value)
			}
		} else {
			// RFC 2326 section 10.12 reserves the first free channel above RTP for RTCP.
			for c = r + 1; c <= 255; c++ {
				if _, _, used := self.channelStream(byte(c)); !used {
					break
				}
			}
			if c > 255 {
				return fmt.Errorf("rtsp: no free RTCP channel above %d", r)
			}
		}
		pair = channelPair{byte(r), byte(c)}
		for _, id := range []byte{pair.rtp, pair.rtcp} {
			if _, _, used := self.channelStream(id); used {
				return fmt.Errorf("rtsp: interleaved channel %d already in use", id)
			}
		}
		if found {
			return fmt.Errorf("rtsp: duplicate interleaved parameter")
		}
		found = true
	}
	self.channels[si] = pair
	return nil
}

func md5hash(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

type controlBase struct {
	uri      url.URL
	fallback bool
}

// setupBaseURL resolves DESCRIBE metadata without changing the session URI.
func setupBaseURL(request string, headers textproto.MIMEHeader) (controlBase, error) {
	base, err := url.Parse(request)
	if err != nil {
		return controlBase{}, err
	}
	for _, key := range []string{"Content-Base", "Content-Location"} {
		value := headers.Get(key)
		if value == "" {
			continue
		}
		ref, err := url.Parse(value)
		if err != nil || (key == "Content-Base" && !ref.IsAbs()) {
			continue
		}
		u := base.ResolveReference(ref)
		if u.Host != "" && (u.Scheme == "rtsp" || u.Scheme == "rtsps") {
			u.User = nil
			return controlBase{uri: *u}, nil
		}
	}
	base.User = nil
	return controlBase{uri: *base, fallback: true}, nil
}

func (b controlBase) resolve(ref *url.URL) string {
	base := b.uri
	// Historically a track under /live is requested as /live/track.
	if b.fallback && ref.Path != "" && !strings.HasSuffix(base.EscapedPath(), "/") {
		if base.RawPath != "" {
			base.RawPath += "/"
		}
		base.Path += "/"
	}
	return base.ResolveReference(ref).String()
}

func (self *Client) Describe() (streams []sdp.Media, err error) {
	res, err := self.handshake(Request{Method: "DESCRIBE", Header: []string{"Accept: application/sdp"}})
	if err != nil {
		return nil, err
	}
	self.setupBase, err = setupBaseURL(self.requestUri, res.Headers)
	if err != nil {
		return
	}
	body := string(res.Body)

	if self.DebugRtsp {
		fmt.Println("<", body)
	}

	_, medias := sdp.Parse(body)

	self.streams = []*Stream{}
	for _, media := range medias {
		stream := &Stream{Sdp: media, client: self, ssrc: new(atomic.Uint64)}
		if err = stream.makeCodecData(); err != nil && DebugRtsp {
			fmt.Println("rtsp: makeCodecData error", err)
		}
		if media.Type == av.AAC && err != nil {
			stream.aacConfigErr = err
			stream.CodecData = nil
		}
		stream.unsupported = errors.Is(err, errUnsupportedCodec)
		err = nil
		self.streams = append(self.streams, stream)
		streams = append(streams, media)
	}
	self.stage = stageDescribeDone
	return
}

func (self *Client) Options() error {
	if _, err := self.handshake(Request{Method: "OPTIONS"}); err != nil {
		return err
	}
	if self.stage < stageOptionsDone {
		self.stage = stageOptionsDone
	}
	return nil
}

func (self *Client) HandleCodecDataChange() (_newcli *Client, err error) {
	newcli := &Client{}
	if self.conn != nil {
		self.conn.authMu.Lock()
	}
	*newcli = *self
	if self.conn != nil {
		self.conn.authMu.Unlock()
	}

	newcli.streams = []*Stream{}
	for _, stream := range self.streams {
		newstream := &Stream{}
		*newstream = *stream
		newstream.client = newcli

		if newstream.isCodecDataChange() {
			if err = newstream.makeCodecData(); err != nil {
				return
			}
			newstream.clearCodecDataChange()
		}
		newcli.streams = append(newcli.streams, newstream)
	}

	_newcli = newcli
	return
}

func (self *Stream) clearCodecDataChange() {
	self.spsChanged = false
	self.ppsChanged = false
}

func (self *Stream) isCodecDataChange() bool {
	if self.spsChanged && self.ppsChanged {
		return true
	}
	return false
}

func (self *Stream) timeScale() int {
	t := self.Sdp.TimeScale
	if t == 0 {
		// https://tools.ietf.org/html/rfc5391
		t = 8000
	}
	return t
}

func (self *Stream) makeCodecData() (err error) {
	if self.Sdp.MP2T && self.mp2t == nil {
		// The SPS and PPS come in band.
		self.useMP2T()
		return
	}
	media := self.Sdp
	if (media.PayloadType >= 96 && media.PayloadType <= 127) || media.Type == av.H264 || media.Type == av.AAC {
		switch media.Type {
		case av.H264:
			for _, nalu := range media.SpropParameterSets {
				if len(nalu) > 0 {
					self.handleH264Payload(0, nalu)
				}
			}

			if len(self.sps) == 0 || len(self.pps) == 0 {
				if nalus, typ := h264parser.SplitNALUs(media.Config); typ != h264parser.NALU_RAW {
					for _, nalu := range nalus {
						if len(nalu) > 0 {
							self.handleH264Payload(0, nalu)
						}
					}
				}
			}

			if len(self.sps) > 0 && len(self.pps) > 0 {
				if self.CodecData, err = h264parser.NewCodecDataFromSPSAndPPS(self.sps, self.pps); err != nil {
					err = fmt.Errorf("rtsp: h264 sps/pps invalid: %s", err)
					return
				}
			} else {
				err = fmt.Errorf("rtsp: missing h264 sps or pps")
				return
			}

		case av.AAC:
			if len(media.Config) == 0 {
				err = fmt.Errorf("rtsp: aac sdp config missing")
				return
			}
			if self.CodecData, err = aacparser.NewCodecDataFromMPEG4AudioConfigBytes(media.Config); err != nil {
				err = fmt.Errorf("rtsp: aac sdp config invalid: %s", err)
				return
			}
		case av.H265:
			if err = self.makeH265CodecData(); err != nil {
				return
			}
		case av.OPUS:
			channelLayout := av.CH_MONO
			if media.ChannelCount == 2 {
				channelLayout = av.CH_STEREO
			}

			self.CodecData = codec.NewOpusCodecData(media.TimeScale, channelLayout)
		default:
			err = fmt.Errorf("%w: Type=%d", errUnsupportedCodec, media.Type)
			return
		}
	} else {
		switch media.PayloadType {
		case 0:
			self.CodecData = codec.NewPCMMulawCodecData()

		case 8:
			self.CodecData = codec.NewPCMAlawCodecData()

		default:
			err = fmt.Errorf("%w: PayloadType=%d", errUnsupportedCodec, media.PayloadType)
			return
		}
	}
	return
}

func (self *Stream) handleBuggyAnnexbH264Packet(timestamp uint32, packet []byte) (isBuggy bool, err error) {
	if len(packet) >= 4 && packet[0] == 0 && packet[1] == 0 && packet[2] == 0 && packet[3] == 1 {
		isBuggy = true
		if nalus, typ := h264parser.SplitNALUs(packet); typ != h264parser.NALU_RAW {
			for _, nalu := range nalus {
				if len(nalu) > 0 {
					if err = self.handleH264Payload(timestamp, nalu); err != nil {
						return
					}
				}
			}
		}
	}
	return
}

func (self *Stream) handleH264Payload(timestamp uint32, packet []byte) (err error) {
	if len(packet) < 2 {
		err = fmt.Errorf("rtp: h264 packet too short")
		return
	}

	var isBuggy bool
	if isBuggy, err = self.handleBuggyAnnexbH264Packet(timestamp, packet); isBuggy {
		return
	}

	naluType := packet[0] & 0x1f

	/*
		Table 7-1 – NAL unit type codes
		1   ￼Coded slice of a non-IDR picture
		5    Coded slice of an IDR picture
		6    Supplemental enhancement information (SEI)
		7    Sequence parameter set
		8    Picture parameter set
		1-23     NAL unit  Single NAL unit packet             5.6
		24       STAP-A    Single-time aggregation packet     5.7.1
		25       STAP-B    Single-time aggregation packet     5.7.1
		26       MTAP16    Multi-time aggregation packet      5.7.2
		27       MTAP24    Multi-time aggregation packet      5.7.2
		28       FU-A      Fragmentation unit                 5.8
		29       FU-B      Fragmentation unit                 5.8
		30-31    reserved                                     -
	*/
	switch {
	case naluType >= 1 && naluType <= 5:
		// One slice of the current picture; handleRtpPacket emits the
		// whole access unit. The block buffer is reused, so copy.
		if naluType == 5 {
			self.auKey = true
		}
		self.au = append(self.au, append([]byte(nil), packet...))

	case naluType == 7: // sps
		if self.client != nil && self.client.DebugRtp {
			fmt.Println("rtsp: got sps")
		}
		if len(self.sps) == 0 {
			self.sps = packet
			self.makeCodecData()
		} else if bytes.Compare(self.sps, packet) != 0 {
			self.spsChanged = true
			self.sps = packet
			if self.client != nil && self.client.DebugRtp {
				fmt.Println("rtsp: sps changed")
			}
		}

	case naluType == 8: // pps
		if self.client != nil && self.client.DebugRtp {
			fmt.Println("rtsp: got pps")
		}
		if len(self.pps) == 0 {
			self.pps = packet
			self.makeCodecData()
		} else if bytes.Compare(self.pps, packet) != 0 {
			self.ppsChanged = true
			self.pps = packet
			if self.client != nil && self.client.DebugRtp {
				fmt.Println("rtsp: pps changed")
			}
		}

	case naluType == 28: // FU-A
		/*
			0                   1                   2                   3
			0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			| FU indicator  |   FU header   |                               |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+                               |
			|                                                               |
			|                         FU payload                            |
			|                                                               |
			|                               +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|                               :...OPTIONAL RTP padding        |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			Figure 14.  RTP payload format for FU-A

			The FU indicator octet has the following format:
			+---------------+
			|0|1|2|3|4|5|6|7|
			+-+-+-+-+-+-+-+-+
			|F|NRI|  Type   |
			+---------------+


			The FU header has the following format:
			+---------------+
			|0|1|2|3|4|5|6|7|
			+-+-+-+-+-+-+-+-+
			|S|E|R|  Type   |
			+---------------+

			S: 1 bit
			When set to one, the Start bit indicates the start of a fragmented
			NAL unit.  When the following FU payload is not the start of a
			fragmented NAL unit payload, the Start bit is set to zero.

			E: 1 bit
			When set to one, the End bit indicates the end of a fragmented NAL
			unit, i.e., the last byte of the payload is also the last byte of
			the fragmented NAL unit.  When the following FU payload is not the
			last fragment of a fragmented NAL unit, the End bit is set to
			zero.

			R: 1 bit
			The Reserved bit MUST be equal to 0 and MUST be ignored by the
			receiver.

			Type: 5 bits
			The NAL unit payload type as defined in table 7-1 of [1].
		*/
		fuIndicator := packet[0]
		fuHeader := packet[1]
		isStart := fuHeader&0x80 != 0
		isEnd := fuHeader&0x40 != 0
		if isStart {
			self.fuStarted = true
			self.fuBuffer = []byte{fuIndicator&0xe0 | fuHeader&0x1f}
		}
		if self.fuStarted {
			self.fuBuffer = append(self.fuBuffer, packet[2:]...)
			if isEnd {
				self.fuStarted = false
				if err = self.handleH264Payload(timestamp, self.fuBuffer); err != nil {
					return
				}
			}
		}

	case naluType == 24: // STAP-A
		/*
			0                   1                   2                   3
			0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|                          RTP Header                           |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|STAP-A NAL HDR |         NALU 1 Size           | NALU 1 HDR    |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|                         NALU 1 Data                           |
			:                                                               :
			+               +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|               | NALU 2 Size                   | NALU 2 HDR    |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|                         NALU 2 Data                           |
			:                                                               :
			|                               +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
			|                               :...OPTIONAL RTP padding        |
			+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+

			Figure 7.  An example of an RTP packet including an STAP-A
			containing two single-time aggregation units
		*/
		packet = packet[1:]
		for len(packet) >= 2 {
			size := int(packet[0])<<8 | int(packet[1])
			if size+2 > len(packet) {
				break
			}
			if err = self.handleH264Payload(timestamp, packet[2:size+2]); err != nil {
				return
			}
			packet = packet[size+2:]
		}
		return

	case naluType >= 6 && naluType <= 23: // other single NALU packet
	case naluType == 25: // STAB-B
	case naluType == 26: // MTAP-16
	case naluType == 27: // MTAP-24
	case naluType == 28: // FU-B

	default:
		err = fmt.Errorf("rtsp: unsupported H264 naluType=%d", naluType)
		return
	}

	return
}

func (self *Stream) handleRtpPacket(packet []byte) (err error) {
	if self.isCodecDataChange() {
		err = ErrCodecDataChange
		return
	}

	if self.client != nil && self.client.DebugRtp {
		fmt.Println("rtp: packet", self.Sdp.Type, "len", len(packet))
		dumpsize := len(packet)
		if dumpsize > 32 {
			dumpsize = 32
		}
		fmt.Print(hex.Dump(packet[:dumpsize]))
	}

	/*
		0                   1                   2                   3
		0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
		+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
		|V=2|P|X|  CC   |M|     PT      |       sequence number         |
		+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
		|                           timestamp                           |
		+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
		|           synchronization source (SSRC) identifier            |
		+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+=+
		|            contributing source (CSRC) identifiers             |
		|                             ....                              |
		+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	*/
	if len(packet) < 12 {
		self.aacPartial = aacFragmentState{}
		err = fmt.Errorf("rtp: packet too short")
		return
	}

	timestamp := binary.BigEndian.Uint32(packet[4:8])
	if self.ssrc != nil {
		self.ssrc.Store(1<<32 | uint64(binary.BigEndian.Uint32(packet[8:12])))
	}

	/*
		Test offset
	*/
	Padding := (packet[0]>>5)&1 == 1
	Extension := (packet[0]>>4)&1 == 1
	CSRCCnt := int(packet[0] & 0x0f)

	RTPHeaderSize := 12

	payloadOffset := RTPHeaderSize
	end := len(packet)
	if end-payloadOffset >= 4*CSRCCnt {
		payloadOffset += 4 * CSRCCnt
	}

	if Extension && end-payloadOffset >= 4 {
		extLen := 4 * int(binary.BigEndian.Uint16(packet[payloadOffset+2:]))
		payloadOffset += 4
		if end-payloadOffset >= extLen {
			payloadOffset += extLen
		}
	}

	if Padding && end-payloadOffset > 0 {
		paddingLen := int(packet[end-1])
		if end-payloadOffset >= paddingLen {
			end -= paddingLen
		}
	}

	if payloadOffset > len(packet) {
		err = fmt.Errorf("rtp: packet too short")
		return
	}
	// The length is known here, so the byte counts even when the codec
	// parse below returns an error. ErrCodecDataChange and a short
	// header returned above and are not counted.
	if self.client != nil {
		self.client.countPayload(end - payloadOffset)
	}

	payload := packet[payloadOffset:]

	/*
		PT 	Encoding Name 	Audio/Video (A/V) 	Clock Rate (Hz) 	Channels 	Reference
		0	PCMU	A	8000	1	[RFC3551]
		1	Reserved
		2	Reserved
		3	GSM	A	8000	1	[RFC3551]
		4	G723	A	8000	1	[Vineet_Kumar][RFC3551]
		5	DVI4	A	8000	1	[RFC3551]
		6	DVI4	A	16000	1	[RFC3551]
		7	LPC	A	8000	1	[RFC3551]
		8	PCMA	A	8000	1	[RFC3551]
		9	G722	A	8000	1	[RFC3551]
		10	L16	A	44100	2	[RFC3551]
		11	L16	A	44100	1	[RFC3551]
		12	QCELP	A	8000	1	[RFC3551]
		13	CN	A	8000	1	[RFC3389]
		14	MPA	A	90000		[RFC3551][RFC2250]
		15	G728	A	8000	1	[RFC3551]
		16	DVI4	A	11025	1	[Joseph_Di_Pol]
		17	DVI4	A	22050	1	[Joseph_Di_Pol]
		18	G729	A	8000	1	[RFC3551]
		19	Reserved	A
		20	Unassigned	A
		21	Unassigned	A
		22	Unassigned	A
		23	Unassigned	A
		24	Unassigned	V
		25	CelB	V	90000		[RFC2029]
		26	JPEG	V	90000		[RFC2435]
		27	Unassigned	V
		28	nv	V	90000		[RFC3551]
		29	Unassigned	V
		30	Unassigned	V
		31	H261	V	90000		[RFC4587]
		32	MPV	V	90000		[RFC2250]
		33	MP2T	AV	90000		[RFC2250]
		34	H263	V	90000		[Chunrong_Zhu]
		35-71	Unassigned	?
		72-76	Reserved for RTCP conflict avoidance				[RFC3551]
		77-95	Unassigned	?
		96-127	dynamic	?			[RFC3551]
	*/
	//payloadType := packet[1]&0x7f

	if self.mp2t != nil {
		return self.handleMP2TPayload(payload[:end-payloadOffset])
	}

	switch self.Sdp.Type {
	case av.H264, av.H265:
		// A new timestamp starts a new picture: the previous one is
		// complete even if its marker packet was lost.
		if timestamp != self.auTS {
			self.flushAU()
			// A fragment whose end packet was lost cannot continue
			// into another picture.
			self.fuStarted = false
			self.fuBuffer = nil
		}
		self.auTS = timestamp
		if self.Sdp.Type == av.H265 {
			err = self.handleH265Payload(payload)
		} else {
			seq := binary.BigEndian.Uint16(packet[2:4])
			ssrc := binary.BigEndian.Uint32(packet[8:12])
			// Only consecutive FU-A packets from one source can form a NAL.
			if self.fuStarted && (seq != self.fuNextSeq || ssrc != self.fuSSRC ||
				len(payload) < 2 || payload[0]&0x1f != 28) {
				self.fuStarted = false
				self.fuBuffer = nil
			}
			err = self.handleH264Payload(timestamp, payload)
			if self.fuStarted {
				self.fuNextSeq = seq + 1
				self.fuSSRC = ssrc
			}
		}
		if err != nil {
			return
		}
		if packet[1]&0x80 != 0 { // marker: last packet of the picture
			self.flushAU()
		}

	case av.AAC:
		seq := binary.BigEndian.Uint16(packet[2:4])
		ssrc := binary.BigEndian.Uint32(packet[8:12])
		return self.handleAACPayload(timestamp, seq, ssrc, packet[1]&0x80 != 0, packet[payloadOffset:end])

	default:
		self.out = append(self.out, frame{data: append([]byte(nil), payload...), ts: timestamp})
	}

	return
}

func (self *Client) Play() (err error) {
	req := Request{
		Method: "PLAY",
		Uri:    self.requestUri,
	}
	req.Header = append(req.Header, "Range: npt=0.000-")
	req.Header = append(req.Header, "Session: "+self.sessionID())
	// A repeated PLAY uses the existing response router. Only initial
	// attempts can leave rejected datagrams to discard on a retry.
	initial := self.conn.playback.Load() == nil
	if initial && self.udp != nil && self.udp.retryPlay {
		if err := self.udp.discardBeforePlay(); err != nil {
			return fmt.Errorf("rtsp: PLAY: %w", err)
		}
	}
	seq, err := self.writeRequest(req)
	if err != nil {
		return err
	}
	if err = self.waitPlay(seq); err != nil {
		if initial && self.udp != nil {
			self.udp.retryPlay = true
		}
		return err
	}
	if !initial {
		return nil
	}
	c := self.conn
	c.sessionMu.Lock()
	if c.stopping.Load() {
		c.sessionMu.Unlock()
		return net.ErrClosed
	}
	c.sessionFrozen = true
	c.sessionMu.Unlock()
	if err := self.startKeepalive(); err != nil {
		return err
	}
	if self.allCodecDataReady() {
		self.stage = stageCodecDataDone
	} else {
		self.stage = stageWaitCodecData
	}
	return
}

// waitPlay keeps RTP and RTCP in wire order for normal routing after PLAY.
// UDP readers already queue datagrams from SETUP onwards.
func (self *Client) waitPlay(seq uint) error {
	if p := self.conn.playback.Load(); p != nil {
		res, err := p.response(seq, self.RtspTimeout)
		if err != nil {
			return err
		}
		if res.StatusCode >= 300 {
			return fmt.Errorf("rtsp: PLAY: status %d", res.StatusCode)
		}
		return self.acceptPlay(&res)
	}
	const maxEarlyBlocks = 1024
	var early [][]byte
	// Provisional responses and early media must not renew the timeout.
	if self.RtspTimeout > 0 {
		self.conn.readLimit = time.Now().Add(self.RtspTimeout)
		defer func() {
			self.conn.readLimit = time.Time{}
			self.conn.SetReadDeadline(time.Time{})
		}()
	}
	for {
		if d := self.conn.readLimit; !d.IsZero() && !time.Now().Before(d) {
			return fmt.Errorf("rtsp: PLAY: %w", os.ErrDeadlineExceeded)
		}
		res, err := self.pollRaw()
		if err != nil {
			return fmt.Errorf("rtsp: PLAY: %w", err)
		}
		if len(res.Block) > 0 {
			if self.udp == nil {
				if len(early)+len(self.earlyBlocks) >= maxEarlyBlocks {
					return fmt.Errorf("rtsp: PLAY: too many early interleaved blocks")
				}
				early = append(early, res.Block)
			}
			continue
		}
		got, err := res.cseq()
		if err != nil {
			return fmt.Errorf("rtsp: PLAY: invalid CSeq: %w", err)
		}
		if got != seq || (res.StatusCode >= 100 && res.StatusCode < 200) {
			continue
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return fmt.Errorf("rtsp: PLAY: status %d", res.StatusCode)
		}
		if err := self.acceptPlay(&res); err != nil {
			return err
		}
		self.earlyBlocks = append(self.earlyBlocks, early...)
		return nil
	}
}

func (self *Client) handleBlock(block []byte) (pkt av.Packet, ok bool, err error) {
	i, rtcp, known := self.channelStream(block[1])
	if !known {
		return pkt, false, fmt.Errorf("rtsp: unknown interleaved channel %d", block[1])
	}
	if rtcp {
		if self.DebugRtp {
			fmt.Println("rtsp: rtcp block len", len(block)-4)
		}
		return
	}

	stream := self.streams[i]

	herr := stream.handleRtpPacket(block[4:])
	if herr != nil {
		if !self.SkipErrRtpBlock {
			err = herr
			return
		}
	}

	pkt, ok = self.popPacket(i)
	return
}

// popPacket returns the oldest ready frame of stream i.
//
// TODO: sync AV by RTCP SR NTP timestamps (RFC 3550); each stream's Time
// starts at its own first packet.
func (self *Client) popPacket(i int) (pkt av.Packet, ok bool) {
	stream := self.streams[i]
	if len(stream.out) == 0 {
		return
	}
	f := stream.out[0]
	stream.out[0] = frame{}
	stream.out = stream.out[1:]
	pkt = av.Packet{
		Data:       f.data,
		IsKeyFrame: f.key,
		Idx:        int8(self.setupMap[i]),
		Time:       stream.time(f.ts),
	}
	if self.DebugRtp {
		fmt.Println("rtp: pktout", pkt.Idx, pkt.Time, len(pkt.Data))
	}
	return pkt, true
}

func (self *Client) readPacket() (av.Packet, error) {
	if len(self.probed) > 0 {
		pkt := self.probed[0]
		self.probed[0] = av.Packet{}
		self.probed = self.probed[1:]
		return pkt, nil
	}
	for {
		pkt, ok, _, err := self.readOne(self.RtspTimeout)
		if ok || err != nil {
			return pkt, err
		}
	}
}

// readOne drains a pending frame or consumes one transport message.
// Return the input size so probing also accounts for incomplete frames.
func (self *Client) readOne(timeout time.Duration) (pkt av.Packet, ok bool, size int, err error) {
	if self.reconnect && self.conn.ctx.Err() != nil {
		return pkt, false, 0, self.conn.ctx.Err()
	}
	// A timestamp change and marker can complete two frames at once.
	for i := range self.streams {
		if pkt, ok = self.popPacket(i); ok {
			return
		}
	}
	if self.udp != nil {
		var p udpPacket
		if p, err = self.udp.next(timeout); err != nil {
			return
		}
		size = len(p.data)
		stream := self.streams[p.stream]
		if !stream.validRTP(p.data) {
			return
		}
		if herr := stream.handleRtpPacket(p.data); herr != nil && !self.SkipErrRtpBlock {
			err = herr
			return
		}
		pkt, ok = self.popPacket(p.stream)
		return
	}
	var res Response
	if len(self.earlyBlocks) > 0 {
		res.Block = self.earlyBlocks[0]
		self.earlyBlocks[0] = nil
		self.earlyBlocks = self.earlyBlocks[1:]
	} else if p := self.conn.playback.Load(); p != nil {
		if res.Block, err = p.block(timeout); err != nil {
			return
		}
	} else if res, err = self.pollRaw(); err != nil || len(res.Block) == 0 {
		return
	}
	size = len(res.Block)
	pkt, ok, err = self.handleBlock(res.Block)
	return
}

func (self *Client) ReadPacket() (pkt av.Packet, err error) {
	if err = self.prepare(stageCodecDataDone); err != nil {
		return
	}
	return self.readPacket()
}

func Handler(h *avutil.RegisterHandler) {
	h.UrlDemuxer = func(uri string) (ok bool, demuxer av.DemuxCloser, err error) {
		if !strings.HasPrefix(uri, "rtsp://") {
			return
		}
		ok = true
		demuxer, err = Dial(uri)
		return
	}
}
