// Package whip receives WebRTC streams published with WHIP (RFC 9725) and
// turns them into av.Packet values, so any vdk muxer (RTSP, HLS, MP4, ...)
// can carry them on.
//
// Server is an http.Handler. A publisher (OBS, a browser, gstreamer
// whipsink, ...) POSTs an SDP offer; the server answers with 201 Created,
// the SDP answer and a Location header naming the session. DELETE on that
// Location ends the session. Candidates are sent in the answer (no trickle
// ICE), which every WHIP client supports.
//
// Each session is a Session, which is an av.Demuxer:
//
//	srv := whip.NewServer(whip.Options{
//		Token: "secret",
//		OnPublish: func(s *whip.Session) {
//			defer s.Close()
//			codecs, err := s.Streams()
//			...
//			for {
//				pkt, err := s.ReadPacket()
//				if err == whip.ErrCodecChanged {
//					codecs, _ = s.Streams() // new SPS/PPS, e.g. higher resolution
//					continue
//				}
//				if err != nil {
//					return
//				}
//				...
//			}
//		},
//	})
//	http.Handle("/whip/", srv)
//
// Browsers send key frames only when asked, so the session sends a PLI
// whenever the last key frame is older than Options.KeyFrameInterval (2s);
// Session.RequestKeyFrame asks at once.
//
// Video is H264, audio is Opus, PCMA or PCMU. Video packets hold one access
// unit in AVCC form (4-byte lengths, no SPS, PPS or AUD), as format/rtsp
// produces; Session.Streams returns the SPS and PPS in the codec data.
package whip

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
)

// DefaultSTUN is the STUN server used unless Options.NoDefaultSTUN is set.
const DefaultSTUN = "stun:stun.l.google.com:19302"

// Defaults for zero Options fields.
const (
	DefaultGatherTimeout  = 2 * time.Second
	DefaultConnectTimeout = 30 * time.Second
	DefaultProbeTimeout   = 10 * time.Second

	DefaultKeyFrameInterval = 2 * time.Second
)

// MaxOfferSize bounds the SDP offer read from a POST body.
const MaxOfferSize = 64 << 10

// Errors returned by a Session.
var (
	ErrNoTracks       = errors.New("whip: no supported track (need H264 video, or Opus, PCMA or PCMU audio)")
	ErrFailed         = errors.New("whip: peer connection failed")
	ErrConnectTimeout = errors.New("whip: peer did not connect in time")
	ErrProbeTimeout   = errors.New("whip: no media in time")

	// ErrCodecChanged is returned once by ReadPacket when the publisher
	// sends new SPS/PPS (browsers raise the resolution after the first
	// seconds). Call Streams for the new codecs and go on reading: the
	// next packet is the key frame that starts with them.
	ErrCodecChanged = errors.New("whip: codec data changed, call Streams")
)

// ICEServer is a STUN or TURN server.
type ICEServer struct {
	URLs       []string // e.g. "stun:host:3478", "turn:host:3478?transport=udp"
	Username   string
	Credential string
}

// Options configure a Server. The zero value works.
type Options struct {
	// Token, when set, must be sent by every request as
	// "Authorization: Bearer <Token>". Requests without it get 401.
	Token string

	// OnPublish is called in its own goroutine for every new session,
	// after the answer has been sent. The session is closed when the
	// publisher sends DELETE, the connection fails, or Close is called.
	// OnPublish should read packets until ReadPacket returns an error.
	OnPublish func(*Session)

	// ICEServers are added to DefaultSTUN.
	ICEServers []ICEServer

	// NoDefaultSTUN leaves DefaultSTUN out (LAN only, or a private STUN
	// server in ICEServers).
	NoDefaultSTUN bool

	// ICECandidates are public IPs of a 1:1 NAT, announced instead of the
	// local host addresses (a server behind NAT with forwarded ports).
	ICECandidates []string

	// PortMin and PortMax limit the local UDP ports.
	PortMin, PortMax uint16

	// GatherTimeout bounds the wait for local ICE candidates before the
	// answer is sent. Default 2s.
	GatherTimeout time.Duration

	// ConnectTimeout closes a session that does not connect in time.
	// Default 30s.
	ConnectTimeout time.Duration

	// ProbeTimeout bounds Session.Streams: tracks that send nothing
	// usable in time are left out. Default 10s.
	ProbeTimeout time.Duration

	// KeyFrameInterval asks the publisher for a key frame (RTCP PLI)
	// whenever the last one is older than this. Browsers send key frames
	// only when asked; OBS has its own interval and is rarely affected.
	// Default 2s; negative turns it off (PLI then goes out only at the
	// start and after packet loss).
	KeyFrameInterval time.Duration

	// Configure, when set, is called last and may change any pion
	// setting, e.g. SetICEUDPMux to serve every session on one UDP port.
	Configure func(*webrtc.SettingEngine)
}

// Server is a WHIP endpoint. It is an http.Handler: POST creates a
// session, DELETE on the returned Location ends it.
type Server struct {
	opts Options

	mu       sync.Mutex
	sessions map[string]*Session
	closed   bool
}

// NewServer creates a server. Mount it on any path; the path of a POST is
// the stream name, see Session.Path.
func NewServer(opts Options) *Server {
	return &Server{opts: opts, sessions: map[string]*Session{}}
}

// Sessions returns the live sessions.
func (s *Server) Sessions() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, 0, len(s.sessions))
	for _, v := range s.sessions {
		out = append(out, v)
	}
	return out
}

// Close ends every session and rejects new ones.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	all := s.sessions
	s.sessions = map[string]*Session{}
	s.mu.Unlock()
	for _, v := range all {
		v.Close()
	}
	return nil
}

// ServeHTTP implements the WHIP endpoint and session resources.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "OPTIONS, POST, DELETE")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Expose-Headers", "Location")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost, http.MethodDelete:
	case http.MethodPatch: // trickle ICE and ICE restarts are not supported
		h.Set("Allow", "OPTIONS, POST, DELETE")
		http.Error(w, "trickle ICE is not supported", http.StatusMethodNotAllowed)
		return
	default:
		h.Set("Allow", "OPTIONS, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		h.Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodDelete {
		s.delete(w, r)
		return
	}
	s.post(w, r)
}

func (s *Server) authorized(r *http.Request) bool {
	if s.opts.Token == "" {
		return true
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(s.opts.Token)) == 1
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	s.mu.Lock()
	sess := s.sessions[id]
	s.mu.Unlock()
	if sess == nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	sess.Close()
	w.WriteHeader(http.StatusOK)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/sdp" {
		http.Error(w, "Content-Type must be application/sdp", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxOfferSize+1))
	if err != nil {
		http.Error(w, "read offer: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(body) > MaxOfferSize {
		http.Error(w, "offer too large", http.StatusRequestEntityTooLarge)
		return
	}

	sess := newSession(s, newID(), r)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		http.Error(w, "server closed", http.StatusServiceUnavailable)
		return
	}
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	answer, err := sess.answer(r.Context(), string(body))
	if err != nil {
		sess.closeWith(err)
		code := http.StatusBadRequest
		if errors.Is(err, errInternal) {
			code = http.StatusInternalServerError
		}
		http.Error(w, err.Error(), code)
		return
	}

	loc := strings.TrimSuffix(r.URL.Path, "/") + "/" + sess.id
	w.Header().Set("Content-Type", "application/sdp")
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, answer)

	if cb := s.opts.OnPublish; cb != nil {
		go cb(sess)
	}
}

func (s *Server) remove(sess *Session) {
	s.mu.Lock()
	if s.sessions[sess.id] == sess {
		delete(s.sessions, sess.id)
	}
	s.mu.Unlock()
}

var errInternal = errors.New("whip: internal error")

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) newPeerConnection() (*webrtc.PeerConnection, error) {
	o := s.opts
	var cfg webrtc.Configuration
	if !o.NoDefaultSTUN {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: []string{DefaultSTUN}})
	}
	for _, v := range o.ICEServers {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: v.URLs, Username: v.Username, Credential: v.Credential})
	}

	se := webrtc.SettingEngine{}
	se.SetSTUNGatherTimeout(time.Second)
	if o.PortMin > 0 && o.PortMax >= o.PortMin {
		if err := se.SetEphemeralUDPPortRange(o.PortMin, o.PortMax); err != nil {
			return nil, fmt.Errorf("%w: port range: %v", errInternal, err)
		}
	}
	if len(o.ICECandidates) > 0 {
		err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External:        o.ICECandidates,
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteReplace,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: ICE candidates: %v", errInternal, err)
		}
	}
	if o.Configure != nil {
		o.Configure(&se)
	}

	me := &webrtc.MediaEngine{}
	if err := registerCodecs(me); err != nil {
		return nil, fmt.Errorf("%w: %v", errInternal, err)
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, fmt.Errorf("%w: %v", errInternal, err)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errInternal, err)
	}
	return pc, nil
}

// registerCodecs accepts only what the demuxer can pass on unchanged.
func registerCodecs(me *webrtc.MediaEngine) error {
	fb := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	video := []webrtc.RTPCodecParameters{}
	for i, profile := range []string{"42001f", "42e01f", "4d001f", "64001f"} {
		for j, mode := range []string{"1", "0"} {
			video = append(video, webrtc.RTPCodecParameters{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:     webrtc.MimeTypeH264,
					ClockRate:    90000,
					SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=" + mode + ";profile-level-id=" + profile,
					RTCPFeedback: fb,
				},
				PayloadType: webrtc.PayloadType(102 + 2*i + j),
			})
		}
	}
	for _, c := range video {
		if err := me.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
			return err
		}
	}
	for _, c := range []webrtc.RTPCodecParameters{
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}, PayloadType: 111},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, PayloadType: 0},
		{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000}, PayloadType: 8},
	} {
		if err := me.RegisterCodec(c, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	}
	return nil
}
