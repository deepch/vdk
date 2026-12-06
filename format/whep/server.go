package whep

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
)

// ErrNotFound is returned by Server.Open for an unknown stream; the
// viewer gets 404.
var ErrNotFound = errors.New("whep: stream not found")

// maxOffer bounds the SDP offer body.
const maxOffer = 64 << 10

// endedTTL keeps the Location of a session that ended by itself (the
// viewer closed its peer connection) valid, so the DELETE that usually
// follows still gets 200.
var endedTTL = 30 * time.Second

// Server is a WHEP endpoint. Each stream is a URL: a viewer POSTs its SDP
// offer to it and gets 201 Created, the SDP answer and a Location naming
// the session; DELETE on the Location hangs up.
//
// Mount it with http.StripPrefix, so the rest of the path is the stream
// name:
//
//	http.Handle("/whep/", http.StripPrefix("/whep/", srv))
//	// POST /whep/cam1 -> Open("cam1")
//	// Location: /whep/cam1/<session id>
type Server struct {
	// Options configure each viewer's peer connection.
	Options Options

	// Token, when set, is the Bearer token a viewer must send in the
	// Authorization header.
	Token string

	// Open returns a reader for the named stream: Streams gives the
	// codecs and ReadPacket the packets, starting at a key frame, until
	// Close. A pubsub.QueueCursor fits, e.g. queue.DelayedGopCount(1).
	// Packets are read only once the viewer is connected. Close may be
	// called more than once. Return ErrNotFound for an unknown name.
	Open func(name string) (av.DemuxCloser, error)

	// AllowOrigin is sent as Access-Control-Allow-Origin. Default "*";
	// "-" sends no CORS headers.
	AllowOrigin string

	mu       sync.Mutex
	sessions map[string]*session
	closed   bool
}

type session struct {
	name  string
	mux   *Muxer
	src   av.DemuxCloser
	ended bool // guarded by Server.mu
}

// Sessions returns the number of viewers.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ss := range s.sessions {
		if !ss.ended {
			n++
		}
	}
	return n
}

// Close hangs up every viewer. Later offers get 503.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	all := s.sessions
	s.sessions = nil
	s.mu.Unlock()
	for _, ss := range all {
		ss.mux.Close()
		ss.src.Close()
	}
	return nil
}

// ServeHTTP handles POST (offer), DELETE (hang up), PATCH (405: no
// trickle ICE) and OPTIONS (CORS preflight).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.cors(w)
	if r.Method == http.MethodOptions {
		w.Header().Set("Accept-Post", "application/sdp")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="whep"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	name := strings.Trim(r.URL.Path, "/")
	switch r.Method {
	case http.MethodPost:
		s.offer(w, r, name)
	case http.MethodDelete:
		s.hangUp(w, name)
	case http.MethodPatch:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "trickle ICE is not supported", http.StatusMethodNotAllowed)
	default:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) cors(w http.ResponseWriter) {
	origin := s.AllowOrigin
	if origin == "-" {
		return
	}
	if origin == "" {
		origin = "*"
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", "POST, DELETE, PATCH, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, If-Match")
	h.Set("Access-Control-Expose-Headers", "Location, Link")
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return true
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(s.Token)) == 1
}

func (s *Server) offer(w http.ResponseWriter, r *http.Request, name string) {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/sdp" {
		http.Error(w, "Content-Type must be application/sdp", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOffer))
	if err != nil || len(body) == 0 {
		http.Error(w, "bad SDP offer", http.StatusBadRequest)
		return
	}
	if name == "" || s.Open == nil {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		http.Error(w, "server closed", http.StatusServiceUnavailable)
		return
	}

	src, err := s.Open(name)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	codecs, err := streams(r.Context(), src)
	if err != nil {
		src.Close()
		http.Error(w, "stream not ready: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	mux := NewMuxer(s.Options)
	answer, err := mux.Answer(r.Context(), codecs, string(body))
	if err != nil {
		src.Close()
		code := http.StatusBadRequest
		if errors.Is(err, ErrNoTracks) {
			code = http.StatusNotAcceptable
		}
		http.Error(w, err.Error(), code)
		return
	}

	id := newID()
	ss := &session{name: name, mux: mux, src: src}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		mux.Close()
		src.Close()
		http.Error(w, "server closed", http.StatusServiceUnavailable)
		return
	}
	if s.sessions == nil {
		s.sessions = map[string]*session{}
	}
	s.sessions[id] = ss
	s.mu.Unlock()
	go s.serve(id, ss)

	h := w.Header()
	h.Set("Content-Type", "application/sdp")
	h.Set("Location", requestPath(r)+"/"+id)
	h.Set("ETag", `"`+id+`"`)
	for _, u := range s.Options.iceServers() {
		// Only STUN: TURN credentials stay on the server.
		if strings.HasPrefix(u, "stun:") || strings.HasPrefix(u, "stuns:") {
			h.Add("Link", "<"+u+`>; rel="ice-server"`)
		}
	}
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, answer)
}

// streams calls src.Streams, giving up with the request.
func streams(ctx context.Context, src av.DemuxCloser) ([]av.CodecData, error) {
	type result struct {
		codecs []av.CodecData
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := src.Streams()
		ch <- result{c, err}
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.codecs, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errors.New("no codecs in 10s")
	}
}

// requestPath is the path the viewer used, before http.StripPrefix.
func requestPath(r *http.Request) string {
	p := r.URL.EscapedPath()
	if u, err := url.ParseRequestURI(r.RequestURI); err == nil && u.Path != "" {
		p = u.EscapedPath()
	}
	return strings.TrimRight(p, "/")
}

// serve copies packets to a viewer from the moment it connects.
func (s *Server) serve(id string, ss *session) {
	defer func() {
		ss.mux.Close()
		ss.src.Close()
		s.mu.Lock()
		ss.ended = true
		s.mu.Unlock()
		time.AfterFunc(endedTTL, func() {
			s.mu.Lock()
			if s.sessions[id] == ss {
				delete(s.sessions, id)
			}
			s.mu.Unlock()
		})
	}()
	select {
	case <-ss.mux.Connected():
	case <-ss.mux.Done():
		return
	}
	// Unblock ReadPacket when the viewer goes away.
	go func() { <-ss.mux.Done(); ss.src.Close() }()
	for {
		pkt, err := ss.src.ReadPacket()
		if err != nil {
			return
		}
		if err := ss.mux.WritePacket(pkt); err != nil {
			return
		}
	}
}

func (s *Server) hangUp(w http.ResponseWriter, path string) {
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	name, id := path[:i], path[i+1:]
	s.mu.Lock()
	ss := s.sessions[id]
	if ss == nil || ss.name != name {
		s.mu.Unlock()
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	delete(s.sessions, id)
	s.mu.Unlock()
	ss.mux.Close()
	ss.src.Close()
	w.WriteHeader(http.StatusOK)
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
