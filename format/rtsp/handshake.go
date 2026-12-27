package rtsp

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// StatusError reports a final RTSP status that stopped the handshake.
type StatusError struct {
	Method     string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("rtsp: %s: status %d", e.Method, e.StatusCode)
}

// roundTrip matches one pre-PLAY request without applying response side effects.
// A single deadline covers the write, early media and all interim responses.
func (self *Client) roundTrip(req Request, deadline time.Time) (Response, error) {
	conn := self.conn
	seq, err := self.writeRequest(req, deadline)
	if err != nil {
		return Response{}, fmt.Errorf("rtsp: %s: %w", req.Method, err)
	}
	if p := conn.playback.Load(); p != nil {
		return p.response(seq, deadline)
	}
	defer conn.limitReads(deadline)()
	for {
		if !time.Now().Before(deadline) {
			return Response{}, fmt.Errorf("rtsp: %s: %w", req.Method, os.ErrDeadlineExceeded)
		}
		res, err := self.readWire()
		if err != nil {
			return Response{}, fmt.Errorf("rtsp: %s: %w", req.Method, err)
		}
		// Only PLAY has a media queue for negotiated channels.
		if len(res.Block) > 0 {
			continue
		}
		values := res.Headers.Values("CSeq")
		if len(values) != 1 {
			return Response{}, fmt.Errorf("rtsp: %s: expected one CSeq", req.Method)
		}
		got, err := strconv.ParseUint(values[0], 10, 64)
		if err != nil {
			return Response{}, fmt.Errorf("rtsp: %s: invalid CSeq: %w", req.Method, err)
		}
		if got != uint64(seq) || (res.StatusCode >= 100 && res.StatusCode < 200) {
			continue
		}
		return res, nil
	}
}

// A redirect resets the DESCRIBE attempt count but keeps the original deadline.
// OPTIONS can establish authentication for the following DESCRIBE.
func (self *Client) handshake(req Request) (Response, error) {
	deadline := operationDeadline(self.RtspTimeout)
	for hops, attempt := 0, 1; ; {
		req.Uri = self.requestUri
		if req.Method == "OPTIONS" {
			req.Header = nil
			if id := self.sessionID(); id != "" {
				req.Header = []string{"Session: " + id}
			}
		}
		res, err := self.roundTrip(req, deadline)
		if err != nil {
			return Response{}, err
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			if req.Method == "DESCRIBE" && len(res.Body) == 0 {
				return Response{}, fmt.Errorf("rtsp: DESCRIBE: empty body (status %d)", res.StatusCode)
			}
			return res, self.handleResp(&res)
		}
		status := &StatusError{Method: req.Method, StatusCode: res.StatusCode}
		if res.StatusCode == 302 {
			if err := self.followRedirect(res, hops, deadline); err != nil {
				return Response{}, fmt.Errorf("%w: %w", status, err)
			}
			hops++
			attempt = 1
			continue
		}
		if attempt == 2 {
			return Response{}, status
		}
		if res.StatusCode == 401 {
			if err := self.handle401(&res); err != nil {
				return Response{}, fmt.Errorf("%w: %w", status, err)
			}
			if req.Method == "OPTIONS" {
				return res, nil
			}
		} else if req.Method != "DESCRIBE" || self.reconnect {
			// Preserve the refusal before a second DESCRIBE can mask it
			// with EOF and trigger a new connection.
			return Response{}, status
		}
		attempt++
	}
}
