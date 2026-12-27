package rtsp

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
	"time"
)

func reconnectReply(c net.Conn, method, status, headers string) {
	r := textproto.NewReader(bufio.NewReader(c))
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		h, err := r.ReadMIMEHeader()
		if err != nil {
			return
		}
		if strings.HasPrefix(line, method+" ") {
			fmt.Fprintf(c, "RTSP/1.0 %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n", status, h.Get("CSeq"), headers)
			return
		}
		fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", h.Get("CSeq"))
	}
}

func TestReconnectForbiddenEOF(t *testing.T) {
	for _, method := range []string{"OPTIONS", "DESCRIBE"} {
		t.Run(method, func(t *testing.T) {
			uri, count := reconnectServer(t, func(c net.Conn, _ int) { reconnectReply(c, method, "403 Forbidden", "") })
			r := NewReconnect(t.Context(), uri, ReconnectOptions{InitialDelay: time.Millisecond, MaxRetries: 1})
			defer r.Close()
			_, err := r.Streams()
			var status *StatusError
			if !errors.As(err, &status) || status.StatusCode != 403 || status.Method != method || count.Load() != 1 {
				t.Fatalf("err=%v sessions=%d", err, count.Load())
			}
		})
	}
}

func reconnectRedirect(t *testing.T, target string) string {
	uri, _ := reconnectServer(t, func(c net.Conn, _ int) {
		reconnectReply(c, "OPTIONS", "302 Found", "Location: "+strings.Replace(target, "rtsp:", "rtsps:", 1)+"\r\n")
	})
	return uri
}

func TestReconnectRedirectTLS(t *testing.T) {
	hs := httptest.NewTLSServer(nil)
	defer hs.Close()
	roots := x509.NewCertPool()
	roots.AddCert(hs.Certificate())
	target, _ := reconnectServer(t, func(c net.Conn, _ int) {
		tc := tls.Server(c, hs.TLS)
		defer tc.Close()
		reconnectMedia(tc, reconnectAudio, block(0, 8, true, 1, 0, []byte{7}))
	})
	r := NewReconnect(t.Context(), reconnectRedirect(t, target), ReconnectOptions{TLSConfig: &tls.Config{RootCAs: roots}, Timeout: time.Second})
	defer r.Close()
	p, err := r.ReadPacket()
	if err != nil || len(p.Data) != 1 || p.Data[0] != 7 {
		t.Fatal(p, err)
	}
}

func TestReconnectRedirectInterrupt(t *testing.T) {
	for _, mode := range []string{"timeout", "close"} {
		t.Run(mode, func(t *testing.T) {
			ready := make(chan struct{}, 2)
			target, _ := reconnectServer(t, func(c net.Conn, _ int) {
				ready <- struct{}{}
				io.Copy(io.Discard, c)
			})
			timeout := 100 * time.Millisecond
			if mode == "close" {
				timeout = time.Minute
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			r := NewReconnect(ctx, reconnectRedirect(t, target), ReconnectOptions{Timeout: timeout, MaxRetries: 1, InitialDelay: time.Millisecond})
			defer r.Close()
			done := make(chan error, 1)
			go func() { _, err := r.Streams(); done <- err }()
			select {
			case <-ready:
			case <-time.After(time.Second):
				t.Fatal("no TLS dial")
			}
			if mode == "close" {
				closed := make(chan error, 1)
				go func() { closed <- r.Close() }()
				select {
				case err := <-closed:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(time.Second):
					t.Fatal("Close stalled during TLS")
				}
			}
			select {
			case err := <-done:
				want := os.ErrDeadlineExceeded
				if mode == "close" {
					want = context.Canceled
				}
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
			case <-time.After(time.Second):
				t.Fatal("TLS handshake stalled")
			}
		})
	}
}

func TestReconnectDescribeAuth(t *testing.T) {
	const challenge = "WWW-Authenticate: Basic realm=\"test\"\r\n"
	for _, tc := range []struct {
		name, headers   string
		final, requests int
	}{
		{"valid", challenge, 200, 2},
		{"missing", "", 401, 1},
		{"rejected", challenge, 401, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := handshakeClient(t, handshakeReply(401, "1", tc.headers, ""), handshakeReply(tc.final, "2", challenge, handshakeSDP))
			c.reconnect = true
			_, err := c.Describe()
			var status *StatusError
			if int(c.conn.cseq) != tc.requests || (tc.final == 200 && err != nil) || (tc.final == 401 && (!errors.As(err, &status) || status.StatusCode != 401 || status.Method != "DESCRIBE")) {
				t.Fatalf("requests=%d err=%v", c.conn.cseq, err)
			}
		})
	}
}
