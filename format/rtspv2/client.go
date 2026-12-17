package rtspv2

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/rtsp/sdp"
	"github.com/pion/rtcp"
)

const (
	SignalStreamRTPStop = iota
	SignalCodecUpdate
)

const (
	VIDEO = "video"
	AUDIO = "audio"
)

const (
	RTPHeaderSize      = 12
	RTCPSenderReport   = 200
	RTCPReceiverReport = 201
)

const (
	DESCRIBE = "DESCRIBE"
	OPTIONS  = "OPTIONS"
	PLAY     = "PLAY"
	SETUP    = "SETUP"
	TEARDOWN = "TEARDOWN"
)

var (
	// ErrClosed is returned by writes after Close, and by Err when the
	// stream stopped because of Close.
	ErrClosed = errors.New("rtspv2: client closed")
	// ErrDesync is returned by Err when the interleaved stream could not
	// be resynchronized: no '$' frame or RTSP answer was found in
	// maxResync bytes.
	ErrDesync = errors.New("rtspv2: lost interleaved framing")
	// ErrQueueFull is returned by Err when the application did not read
	// OutgoingPacketQueue or OutgoingProxyQueue.
	ErrQueueFull = errors.New("rtspv2: outgoing queue full")
)

const (
	// teardownTimeout bounds the TEARDOWN Close sends.
	teardownTimeout = time.Second
	// keepAlivePeriod is the period of the OPTIONS keep-alive.
	keepAlivePeriod = 25 * time.Second
	// maxResync is how many bytes are dropped looking for the next frame
	// before the stream is given up.
	maxResync = 1 << 20
	// maxResponseBody bounds the body of an RTSP answer read while playing.
	maxResponseBody = 1 << 20
)

var rtspPrefix = []byte("RTSP/")

type RTSPClient struct {
	control             string
	seq                 int
	session             string
	realm               string
	nonce               string
	username            string
	password            string
	startVideoTS        int64
	startAudioTS        int64
	videoID             int
	audioID             int
	videoIDX            int8
	audioIDX            int8
	mediaSDP            []sdp.Media
	SDPRaw              []byte
	conn                net.Conn
	connRW              *bufio.ReadWriter
	pURL                *url.URL
	headers             map[string]string
	Signals             chan int
	OutgoingProxyQueue  chan *[]byte
	OutgoingPacketQueue chan *av.Packet
	clientDigest        bool
	clientBasic         bool
	fuStarted           bool
	options             RTSPClientOptions
	BufferRtpPacket     *bytes.Buffer
	vps                 []byte
	sps                 []byte
	pps                 []byte
	CodecData           []av.CodecData
	AudioTimeLine       time.Duration
	AudioTimeScale      int64
	audioCodec          av.CodecType
	videoCodec          av.CodecType
	PreAudioTS          int64
	PreVideoTS          int64
	PreSequenceNumber   int
	FPS                 int
	WaitCodec           bool
	chTMP               int
	timestamp           int64
	sequenceNumber      int
	end                 int
	offset              int

	// channels are the interleaved RTP channels of the SETUP answers;
	// RTCP is on channel+1.
	channels []int
	// videoSSRC and audioSSRC are 1<<32|SSRC of the last RTP packet of
	// the track, 0 before the first one.
	videoSSRC atomic.Uint64
	audioSSRC atomic.Uint64

	// writeMu serializes writes to conn: requests, keep-alives, RTCP.
	writeMu   sync.Mutex
	done      chan struct{} // closed by Close
	closeOnce sync.Once
	// streamDone is closed when the reader goroutine has returned.
	streamDone chan struct{}
	errMu      sync.Mutex
	err        error
}

type RTSPClientOptions struct {
	Debug              bool
	URL                string
	DialTimeout        time.Duration
	ReadWriteTimeout   time.Duration
	DisableAudio       bool
	OutgoingProxy      bool
	InsecureSkipVerify bool
}

func newClient(options RTSPClientOptions) (*RTSPClient, error) {
	client := &RTSPClient{
		headers:             make(map[string]string),
		Signals:             make(chan int, 100),
		OutgoingProxyQueue:  make(chan *[]byte, 3000),
		OutgoingPacketQueue: make(chan *av.Packet, 3000),
		BufferRtpPacket:     bytes.NewBuffer([]byte{}),
		videoID:             -1,
		audioID:             -2,
		videoIDX:            -1,
		audioIDX:            -2,
		options:             options,
		AudioTimeScale:      8000,
		done:                make(chan struct{}),
		streamDone:          make(chan struct{}),
	}
	client.headers["User-Agent"] = "Lavf58.76.100"
	// HTML entities and the default port 554 (rtsp) or 322 (rtsps).
	if err := client.parseURL(html.UnescapeString(options.URL)); err != nil {
		return nil, err
	}
	return client, nil
}

func Dial(options RTSPClientOptions) (*RTSPClient, error) {
	return dial(options, nil, nil)
}

// DialWithConn runs the RTSP session over an existing connection, e.g.
// one made through a proxy. For rtsps the TLS handshake is done on conn.
// On error the caller closes conn.
func DialWithConn(options RTSPClientOptions, conn net.Conn) (*RTSPClient, error) {
	client, err := newClient(options)
	if err != nil {
		return nil, err
	}
	if err = client.start(conn, nil, nil); err != nil {
		return nil, err
	}
	return client, nil
}

// ReplayDial plays an ONVIF recording (ONVIF Streaming Spec, section 6)
// from startTime, e.g. "20210929T210000Z".
func ReplayDial(options RTSPClientOptions, startTime string) (*RTSPClient, error) {
	return dial(options,
		map[string]string{"Require": "onvif-replay"},
		map[string]string{"Require": "onvif-replay", "Scale": "1.000000", "Speed": "1.000000", "Range": "clock=" + startTime + "-"})
}

func dial(options RTSPClientOptions, setupHeaders, playHeaders map[string]string) (*RTSPClient, error) {
	client, err := newClient(options)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", client.pURL.Host, options.DialTimeout)
	if err != nil {
		return nil, err
	}
	if err = client.start(conn, setupHeaders, playHeaders); err != nil {
		conn.Close()
		return nil, err
	}
	return client, nil
}

// start runs OPTIONS, DESCRIBE, SETUP and PLAY on conn, then reads the
// stream in a goroutine.
func (client *RTSPClient) start(conn net.Conn, setupHeaders, playHeaders map[string]string) error {
	err := conn.SetDeadline(time.Now().Add(client.options.ReadWriteTimeout))
	if err != nil {
		return err
	}
	if client.pURL.Scheme == "rtsps" {
		tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: client.options.InsecureSkipVerify, ServerName: client.pURL.Hostname()})
		err = tlsConn.Handshake()
		if err != nil {
			return err
		}
		conn = tlsConn
	}
	client.conn = conn
	client.connRW = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	err = client.request(OPTIONS, nil, client.pURL.String(), false, false)
	if err != nil {
		return err
	}
	err = client.request(DESCRIBE, map[string]string{"Accept": "application/sdp"}, client.pURL.String(), false, false)
	if err != nil {
		return err
	}
	for _, i2 := range client.mediaSDP {
		if (i2.AVType != VIDEO && i2.AVType != AUDIO) || (client.options.DisableAudio && i2.AVType == AUDIO) {
			//TODO check it
			if strings.Contains(string(client.SDPRaw), "LaunchDigital") {
				client.chTMP += 2
			}
			continue
		}
		headers := map[string]string{"Transport": "RTP/AVP/TCP;unicast;interleaved=" + strconv.Itoa(client.chTMP) + "-" + strconv.Itoa(client.chTMP+1)}
		for k, v := range setupHeaders {
			headers[k] = v
		}
		err = client.request(SETUP, headers, client.ControlTrack(i2.Control), false, false)
		if err != nil {
			return err
		}
		client.channels = append(client.channels, client.chTMP)
		if i2.AVType == VIDEO {
			client.addVideoCodec(i2)
			client.videoIDX = int8(len(client.CodecData) - 1)
			client.videoID = client.chTMP
		}
		if i2.AVType == AUDIO {
			client.audioID = client.chTMP
			var CodecData av.AudioCodecData
			switch i2.Type {
			case av.AAC:
				CodecData, err = aacparser.NewCodecDataFromMPEG4AudioConfigBytes(i2.Config)
				if err == nil {
					client.Println("Audio AAC bad config")
				}
			case av.OPUS:
				var cl av.ChannelLayout
				switch i2.ChannelCount {
				case 1:
					cl = av.CH_MONO
				case 2:
					cl = av.CH_STEREO
				default:
					cl = av.CH_MONO
				}
				CodecData = codec.NewOpusCodecData(i2.TimeScale, cl)
			case av.PCM_MULAW:
				CodecData = codec.NewPCMMulawCodecData()
			case av.PCM_ALAW:
				CodecData = codec.NewPCMAlawCodecData()
			case av.PCM:
				CodecData = codec.NewPCMCodecData()
			default:
				client.Println("Audio Codec", i2.Type, "not supported")
			}
			if CodecData != nil {
				client.CodecData = append(client.CodecData, CodecData)
				client.audioIDX = int8(len(client.CodecData) - 1)
				client.audioCodec = CodecData.Type()
				if i2.TimeScale != 0 {
					client.AudioTimeScale = int64(i2.TimeScale)
				}
			}
		}
		client.chTMP += 2
	}
	err = client.request(PLAY, playHeaders, client.control, false, false)
	if err != nil {
		return err
	}
	go client.startStream()
	return nil
}

func (client *RTSPClient) SeekTime(startTime string, scale float64, endTime string) error {
	// Prepare new PLAY request headers
	scaleStr := fmt.Sprintf("%.6f", scale)
	headers := map[string]string{
		"Require": "onvif-replay",
		"Scale":   scaleStr,
		"Range":   "clock=" + startTime + "-" + endTime}
	// Send the PLAY request with the new scale
	err := client.request(PLAY, headers, client.control, false, true)
	if err != nil {
		client.Println("Failed to Change SEEKTIME", err)
		return fmt.Errorf("failed to change speed: %w", err)
	}
	return nil
}

func (client *RTSPClient) ChangeSpeed(scale float64) error {
	// Convert scale to string format
	scaleStr := fmt.Sprintf("%.6f", scale)
	// Prepare new PLAY request headers
	headers := map[string]string{
		"Require": "onvif-replay",
		"Scale":   scaleStr,
		"Speed":   "1.000000"}
	// Send the PLAY request with the new scale
	err := client.request(PLAY, headers, client.control, false, true)
	if err != nil {
		return fmt.Errorf("failed to change speed: %w", err)
	}
	client.Println("Speed changed to scale:", scale)
	return nil
}

func (client *RTSPClient) ControlTrack(track string) string {
	if strings.Contains(track, "rtsp://") {
		return track
	}
	if !strings.HasSuffix(client.control, "/") {
		track = "/" + track
	}
	return client.control + track
}

// startStream reads the interleaved stream until it fails or Close is
// called, then sends SignalStreamRTPStop.
func (client *RTSPClient) startStream() {
	defer close(client.streamDone)
	err := client.readLoop()
	client.errMu.Lock()
	client.err = err
	client.errMu.Unlock()
	client.Println("RTSP Client RTP stop:", err)
	select {
	case client.Signals <- SignalStreamRTPStop:
	case <-client.done:
	}
}

// Err returns why the stream stopped: ErrClosed after Close, or the read
// error, e.g. a server that closed the connection. It is nil while the
// stream runs and set before SignalStreamRTPStop is sent.
func (client *RTSPClient) Err() error {
	client.errMu.Lock()
	defer client.errMu.Unlock()
	return client.err
}

func (client *RTSPClient) closed() bool {
	select {
	case <-client.done:
		return true
	default:
		return false
	}
}

// signal sends s on Signals unless the client is closed.
func (client *RTSPClient) signal(s int) {
	select {
	case client.Signals <- s:
	case <-client.done:
	}
}

func (client *RTSPClient) readLoop() error {
	r := client.connRW.Reader
	keepAlive := time.Now()
	for {
		if client.closed() {
			return ErrClosed
		}
		if err := client.conn.SetReadDeadline(time.Now().Add(client.options.ReadWriteTimeout)); err != nil {
			return client.readErr("deadline", err)
		}
		if time.Since(keepAlive) > keepAlivePeriod {
			if err := client.request(OPTIONS, map[string]string{"Require": "implicit-play"}, client.control, false, true); err != nil {
				if client.closed() {
					return ErrClosed
				}
				return fmt.Errorf("rtspv2: keep-alive: %w", err)
			}
			keepAlive = time.Now()
		}
		// Every message is at least 5 bytes: "RTSP/" or a '$' header
		// and the first byte of the RTP or RTCP header.
		h, err := r.Peek(5)
		if err != nil {
			return client.readErr("frame header", err)
		}
		switch {
		case h[0] == '$' && client.validFrame(h, false):
			err = client.readFrame()
		case bytes.HasPrefix(h, rtspPrefix):
			err = client.skipResponse()
		default:
			err = client.resync()
		}
		if err != nil {
			return err
		}
	}
}

// validFrame checks the interleaved header h ('$', channel, length, and
// the first RTP/RTCP byte): a length that holds an RTCP header and RTP
// version 2. strict, used while resynchronizing, also wants a channel of
// the session and an RTP header on an RTP channel.
func (client *RTSPClient) validFrame(h []byte, strict bool) bool {
	length := int(binary.BigEndian.Uint16(h[2:4]))
	if length < 4 || h[4]>>6 != 2 {
		return false
	}
	if !strict || len(client.channels) == 0 {
		return true
	}
	ch := int(h[1])
	for _, c := range client.channels {
		if ch == c {
			return length >= RTPHeaderSize
		}
		if ch == c+1 {
			return true
		}
	}
	return false
}

// readFrame reads one '$' frame and queues its packets.
func (client *RTSPClient) readFrame() error {
	r := client.connRW.Reader
	h, _ := r.Peek(4)
	channel := int(h[1])
	length := int(binary.BigEndian.Uint16(h[2:4]))
	content := make([]byte, 4+length)
	if n, err := io.ReadFull(r, content); err != nil {
		return client.readErr(fmt.Sprintf("frame on channel %d, %d of %d bytes", channel, n, len(content)), err)
	}
	if client.options.OutgoingProxy {
		if len(client.OutgoingProxyQueue) >= 2000 {
			return fmt.Errorf("%w: OutgoingProxyQueue", ErrQueueFull)
		}
		select {
		case client.OutgoingProxyQueue <- &content:
		case <-client.done:
			return ErrClosed
		}
	}
	pkts, got := client.RTPDemuxer(&content)
	if !got {
		return nil
	}
	for _, pkt := range pkts {
		if len(client.OutgoingPacketQueue) > 2000 {
			return fmt.Errorf("%w: OutgoingPacketQueue", ErrQueueFull)
		}
		select {
		case client.OutgoingPacketQueue <- pkt:
		case <-client.done:
			return ErrClosed
		}
	}
	return nil
}

// skipResponse reads an RTSP answer that arrives while playing, e.g. to a
// keep-alive, with its body.
func (client *RTSPClient) skipResponse() error {
	tp := textproto.NewReader(client.connRW.Reader)
	status, err := tp.ReadLine()
	if err != nil {
		return client.readErr("RTSP answer", err)
	}
	hdr, err := tp.ReadMIMEHeader()
	if err != nil {
		return client.readErr("RTSP answer headers", err)
	}
	client.Println("RTSP Client answer:", status)
	if v := hdr.Get("Content-Length"); v != "" {
		size, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || size < 0 || size > maxResponseBody {
			return fmt.Errorf("rtspv2: RTSP answer with Content-Length %q", v)
		}
		if _, err = client.connRW.Reader.Discard(size); err != nil {
			return client.readErr("RTSP answer body", err)
		}
	}
	return nil
}

// resync drops bytes until the next valid '$' frame or RTSP answer, after
// a lost or corrupted frame (#40).
func (client *RTSPClient) resync() error {
	r := client.connRW.Reader
	for dropped := 1; dropped <= maxResync; dropped++ {
		if _, err := r.Discard(1); err != nil {
			return client.readErr("resync", err)
		}
		if dropped%4096 == 0 {
			if client.closed() {
				return ErrClosed
			}
			if err := client.conn.SetReadDeadline(time.Now().Add(client.options.ReadWriteTimeout)); err != nil {
				return client.readErr("deadline", err)
			}
		}
		h, err := r.Peek(5)
		if err != nil {
			return client.readErr("resync", err)
		}
		if (h[0] == '$' && client.validFrame(h, true)) || bytes.HasPrefix(h, rtspPrefix) {
			client.Println("RTSP Client RTP resync: dropped", dropped, "bytes")
			return nil
		}
	}
	return fmt.Errorf("%w: no frame in %d bytes", ErrDesync, maxResync)
}

// readErr describes a failed read of what.
func (client *RTSPClient) readErr(what string, err error) error {
	if client.closed() {
		return ErrClosed
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("rtspv2: server closed the connection (%s): %w", what, err)
	}
	return fmt.Errorf("rtspv2: read %s: %w", what, err)
}

// send writes a request. Writes are serialized; after Close only its
// TEARDOWN is written.
func (client *RTSPClient) send(method string, customHeaders map[string]string, uri string) error {
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	if method == TEARDOWN {
		if err := client.conn.SetWriteDeadline(time.Now().Add(teardownTimeout)); err != nil {
			return err
		}
	} else if err := client.writeDeadline(); err != nil {
		return err
	}
	client.seq++
	builder := bytes.Buffer{}
	builder.WriteString(fmt.Sprintf("%s %s RTSP/1.0\r\n", method, uri))
	builder.WriteString(fmt.Sprintf("CSeq: %d\r\n", client.seq))
	if client.clientDigest {
		builder.WriteString(fmt.Sprintf("Authorization: %s\r\n", client.createDigest(method, uri)))
	}
	for k, v := range customHeaders {
		builder.WriteString(fmt.Sprintf("%s: %s\r\n", k, v))
	}
	for k, v := range client.headers {
		builder.WriteString(fmt.Sprintf("%s: %s\r\n", k, v))
	}
	builder.WriteString("\r\n")
	client.Println(builder.String())
	if _, err := client.connRW.WriteString(builder.String()); err != nil {
		return err
	}
	return client.connRW.Flush()
}

// writeDeadline sets the write deadline, under writeMu, or returns
// ErrClosed. The deadline is set before the check: Close sets its own
// one after closing done, so a write never outlives Close's deadline.
func (client *RTSPClient) writeDeadline() error {
	err := client.conn.SetWriteDeadline(time.Now().Add(client.options.ReadWriteTimeout))
	if client.closed() {
		return ErrClosed
	}
	return err
}

func (client *RTSPClient) request(method string, customHeaders map[string]string, uri string, one bool, nores bool) (err error) {
	if err = client.send(method, customHeaders, uri); err != nil || nores {
		return
	}
	err = client.conn.SetReadDeadline(time.Now().Add(client.options.ReadWriteTimeout))
	if err != nil {
		return
	}
	builder := bytes.Buffer{}
	var isPrefix bool
	var line []byte
	var contentLen int
	res := make(map[string]string)
	for {
		line, isPrefix, err = client.connRW.ReadLine()
		if err != nil {
			return
		}
		if strings.Contains(string(line), "RTSP/1.0") && (!strings.Contains(string(line), "200") && !strings.Contains(string(line), "401")) {
			time.Sleep(1 * time.Second)
			err = errors.New("Camera send status" + string(line))
			return
		}
		builder.Write(line)
		if !isPrefix {
			builder.WriteString("\r\n")
		}
		if len(line) == 0 {
			break
		}
		splits := strings.SplitN(string(line), ":", 2)
		if len(splits) == 2 {
			if splits[0] == "Content-length" {
				splits[0] = "Content-Length"
			}
			if val, ok := res[splits[0]]; ok {
				if splits[0] == "WWW-Authenticate" && strings.Contains(val, "Digest") && strings.Contains(splits[1], "Basic") {
					// prioritise digest authentication
					continue
				}
			}
			res[splits[0]] = splits[1]
		}
	}
	if val, ok := res["WWW-Authenticate"]; ok {
		if strings.Contains(val, "Digest") {
			client.realm = stringInBetween(val, "realm=\"", "\"")
			client.nonce = stringInBetween(val, "nonce=\"", "\"")
			client.clientDigest = true
		} else if strings.Contains(val, "Basic") {
			client.headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(client.username+":"+client.password))
			client.clientBasic = true
		}
		if !one {
			err = client.request(method, customHeaders, uri, true, false)
			return
		}
		err = errors.New("RTSP Client Unauthorized 401")
		return
	}
	if val, ok := res["Session"]; ok {
		splits2 := strings.Split(val, ";")
		client.session = strings.TrimSpace(splits2[0])
		client.headers["Session"] = strings.TrimSpace(splits2[0])
	}
	if val, ok := res["Content-Base"]; ok {
		client.control = strings.TrimSpace(val)
	}
	if val, ok := res["RTP-Info"]; ok {
		splits := strings.Split(val, ",")
		for _, v := range splits {
			splits2 := strings.Split(v, ";")
			for _, vs := range splits2 {
				if strings.Contains(vs, "rtptime") {
					splits3 := strings.Split(vs, "=")
					if len(splits3) == 2 {
						if client.startVideoTS == 0 {
							ts, _ := strconv.Atoi(strings.TrimSpace(splits3[1]))
							client.startVideoTS = int64(ts)
						} else {
							ts, _ := strconv.Atoi(strings.TrimSpace(splits3[1]))
							client.startAudioTS = int64(ts)
						}
					}
				}
			}
		}
	}
	if method == DESCRIBE {
		if val, ok := res["Content-Length"]; ok {
			contentLen, err = strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return
			}
			client.SDPRaw = make([]byte, contentLen)
			_, err = io.ReadFull(client.connRW, client.SDPRaw)
			if err != nil {
				return
			}
			builder.Write(client.SDPRaw)
			_, client.mediaSDP = sdp.Parse(string(client.SDPRaw))
		}
	}
	if method == SETUP {
		//deep := stringInBetween(builder.String(), "interleaved=", ";")
		if val, ok := res["Transport"]; ok {
			splits2 := strings.Split(val, ";")
			for _, vs := range splits2 {
				if strings.Contains(vs, "interleaved") {
					splits3 := strings.Split(vs, "=")
					if len(splits3) == 2 {
						splits4 := strings.Split(splits3[1], "-")
						if len(splits4) == 2 {
							if val, err := strconv.Atoi(splits4[0]); err == nil {
								client.chTMP = val
							}
						}
					}
				}
			}
		}

	}
	client.Println(builder.String())
	return
}

// Close sends TEARDOWN, closes the connection and waits for the reader
// goroutine. It returns within about two seconds whatever the server
// does, and may be called more than once, also concurrently.
func (client *RTSPClient) Close() {
	client.closeOnce.Do(func() {
		close(client.done)
		if client.conn == nil {
			return
		}
		// Cut a write in flight short; see writeDeadline.
		client.conn.SetWriteDeadline(time.Now().Add(teardownTimeout))
		err := client.send(TEARDOWN, nil, client.control)
		client.Println("RTSP Client TEARDOWN", err)
		err = client.conn.Close()
		client.Println("RTSP Client Close", err)
	})
	<-client.streamDone
}

// WriteRTCP sends an RTCP packet, or a compound packet, to the server on
// the RTCP channel of track idx (the av.Packet.Idx of its packets), e.g.
// a PLI to ask for a key frame (#36). It is safe to call from any
// goroutine.
func (client *RTSPClient) WriteRTCP(idx int8, data []byte) error {
	ch, ok := client.rtpChannel(idx)
	if !ok {
		return fmt.Errorf("rtspv2: no track %d", idx)
	}
	if len(data) < 4 || len(data) > 65535 || data[0]>>6 != 2 {
		return fmt.Errorf("rtspv2: not an RTCP packet (%d bytes)", len(data))
	}
	frame := make([]byte, 4, 4+len(data))
	frame[0], frame[1] = '$', byte(ch+1)
	binary.BigEndian.PutUint16(frame[2:], uint16(len(data)))
	frame = append(frame, data...)
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	if err := client.writeDeadline(); err != nil {
		return err
	}
	if _, err := client.connRW.Write(frame); err != nil {
		return err
	}
	return client.connRW.Flush()
}

// WritePacketRTCP marshals pkts and sends them as one compound packet
// with WriteRTCP:
//
//	ssrc, _ := client.SSRC(idx)
//	client.WritePacketRTCP(idx, &rtcp.PictureLossIndication{MediaSSRC: ssrc})
func (client *RTSPClient) WritePacketRTCP(idx int8, pkts ...rtcp.Packet) error {
	data, err := rtcp.Marshal(pkts)
	if err != nil {
		return err
	}
	return client.WriteRTCP(idx, data)
}

// SSRC returns the SSRC of the last RTP packet of track idx, the media
// SSRC of the feedback packets sent with WritePacketRTCP. ok is false
// before the first packet.
func (client *RTSPClient) SSRC(idx int8) (ssrc uint32, ok bool) {
	var v uint64
	switch {
	case idx < 0:
	case idx == client.videoIDX:
		v = client.videoSSRC.Load()
	case idx == client.audioIDX:
		v = client.audioSSRC.Load()
	}
	return uint32(v), v != 0
}

// rtpChannel returns the interleaved RTP channel of track idx.
func (client *RTSPClient) rtpChannel(idx int8) (int, bool) {
	switch {
	case idx < 0:
	case idx == client.videoIDX && client.videoID >= 0:
		return client.videoID, true
	case idx == client.audioIDX && client.audioID >= 0:
		return client.audioID, true
	}
	return 0, false
}

func (client *RTSPClient) parseURL(rawURL string) error {
	l, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	username := l.User.Username()
	password, _ := l.User.Password()
	l.User = nil
	if l.Port() == "" {
		switch l.Scheme {
		case "rtsps":
			l.Host = fmt.Sprintf("%s:%s", l.Host, "322")
		default:
			l.Host = fmt.Sprintf("%s:%s", l.Host, "554")
		}
	}
	if l.Scheme != "rtsp" && l.Scheme != "rtsps" {
		l.Scheme = "rtsp"
	}
	client.pURL = l
	client.username = username
	client.password = password
	client.control = l.String()
	return nil
}

func (client *RTSPClient) createDigest(method string, uri string) string {
	md5UserRealmPwd := fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%s:%s:%s", client.username, client.realm, client.password))))
	md5MethodURL := fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%s:%s", method, uri))))
	response := fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%s:%s:%s", md5UserRealmPwd, client.nonce, md5MethodURL))))
	Authorization := fmt.Sprintf("Digest username=\"%s\", realm=\"%s\", nonce=\"%s\", uri=\"%s\", response=\"%s\"", client.username, client.realm, client.nonce, uri, response)
	return Authorization
}

func stringInBetween(str string, start string, end string) (result string) {
	s := strings.Index(str, start)
	if s == -1 {
		return
	}
	str = str[s+len(start):]
	e := strings.Index(str, end)
	if e == -1 {
		return
	}
	str = str[:e]
	return str
}

// addVideoCodec adds the codec data of an H.264 or H.265 media of the SDP.
// When the SDP has no parameter sets (sprop-parameter-sets, sprop-vps/sps/
// pps), or they do not parse, it adds empty codec data of the type, so that
// the video keeps its stream index, and sets WaitCodec: the codec data is
// replaced, with SignalCodecUpdate, when the parameter sets come in the
// stream. Before, H.265 did not set WaitCodec, and parameter sets that did
// not parse left the video out of CodecData.
func (client *RTSPClient) addVideoCodec(media sdp.Media) {
	switch media.Type {
	case av.H264:
		client.videoCodec = av.H264
		client.FPS = media.FPS
		if len(media.SpropParameterSets) > 1 {
			if codecData, err := h264parser.NewCodecDataFromSPSAndPPS(media.SpropParameterSets[0], media.SpropParameterSets[1]); err == nil {
				client.sps = media.SpropParameterSets[0]
				client.pps = media.SpropParameterSets[1]
				client.CodecData = append(client.CodecData, codecData)
				return
			}
		}
		client.CodecData = append(client.CodecData, h264parser.CodecData{})
		client.WaitCodec = true
	case av.H265:
		client.videoCodec = av.H265
		if len(media.SpropVPS) > 1 && len(media.SpropSPS) > 1 && len(media.SpropPPS) > 1 {
			if codecData, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(media.SpropVPS, media.SpropSPS, media.SpropPPS); err == nil {
				client.vps = media.SpropVPS
				client.sps = media.SpropSPS
				client.pps = media.SpropPPS
				client.CodecData = append(client.CodecData, codecData)
				return
			}
		}
		client.CodecData = append(client.CodecData, h265parser.CodecData{})
		client.WaitCodec = true
	default:
		client.Println("SDP Video Codec Type Not Supported", media.Type)
	}
}

func (client *RTSPClient) CodecUpdateSPS(val []byte) {
	if client.videoCodec != av.H264 && client.videoCodec != av.H265 {
		return
	}
	if bytes.Compare(val, client.sps) == 0 {
		return
	}
	client.sps = val
	if (client.videoCodec == av.H264 && len(client.pps) == 0) || (client.videoCodec == av.H265 && (len(client.vps) == 0 || len(client.pps) == 0)) {
		return
	}
	var codecData av.VideoCodecData
	var err error
	switch client.videoCodec {
	case av.H264:
		client.Println("Codec Update SPS", val)
		codecData, err = h264parser.NewCodecDataFromSPSAndPPS(val, client.pps)
		if err != nil {
			client.Println("Parse Codec Data Error", err)
			return
		}
	case av.H265:
		codecData, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(client.vps, val, client.pps)
		if err != nil {
			client.Println("Parse Codec Data Error", err)
			return
		}
	}
	if len(client.CodecData) > 0 {
		for i, i2 := range client.CodecData {
			if i2.Type().IsVideo() {
				client.CodecData[i] = codecData
			}
		}
	} else {
		client.CodecData = append(client.CodecData, codecData)
	}
	client.signal(SignalCodecUpdate)
}

func (client *RTSPClient) CodecUpdatePPS(val []byte) {
	if client.videoCodec != av.H264 && client.videoCodec != av.H265 {
		return
	}
	if bytes.Compare(val, client.pps) == 0 {
		return
	}
	client.pps = val
	if (client.videoCodec == av.H264 && len(client.sps) == 0) || (client.videoCodec == av.H265 && (len(client.vps) == 0 || len(client.sps) == 0)) {
		return
	}
	var codecData av.VideoCodecData
	var err error
	switch client.videoCodec {
	case av.H264:
		client.Println("Codec Update PPS", val)
		codecData, err = h264parser.NewCodecDataFromSPSAndPPS(client.sps, val)
		if err != nil {
			client.Println("Parse Codec Data Error", err)
			return
		}
	case av.H265:
		codecData, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(client.vps, client.sps, val)
		if err != nil {
			client.Println("Parse Codec Data Error", err)
			return
		}
	}
	if len(client.CodecData) > 0 {
		for i, i2 := range client.CodecData {
			if i2.Type().IsVideo() {
				client.CodecData[i] = codecData
			}
		}
	} else {
		client.CodecData = append(client.CodecData, codecData)
	}
	client.signal(SignalCodecUpdate)
}

func (client *RTSPClient) CodecUpdateVPS(val []byte) {
	if client.videoCodec != av.H265 {
		return
	}
	if bytes.Compare(val, client.vps) == 0 {
		return
	}
	client.vps = val
	if len(client.sps) == 0 || len(client.pps) == 0 {
		return
	}
	codecData, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(val, client.sps, client.pps)
	if err != nil {
		client.Println("Parse Codec Data Error", err)
		return
	}
	if len(client.CodecData) > 0 {
		for i, i2 := range client.CodecData {
			if i2.Type().IsVideo() {
				client.CodecData[i] = codecData
			}
		}
	} else {
		client.CodecData = append(client.CodecData, codecData)
	}

	client.signal(SignalCodecUpdate)

}

// Println mini logging functions
func (client *RTSPClient) Println(v ...interface{}) {
	if client.options.Debug {
		log.Println(v...)
	}
}

// binSize
func binSize(val int) []byte {
	buf := make([]byte, 4)
	binary.BigEndian.PutUint32(buf, uint32(val))
	return buf
}

func isRTCPPacket(content []byte) bool {
	rtcpPacketType := content[5]
	return rtcpPacketType == RTCPSenderReport || rtcpPacketType == RTCPReceiverReport
}
