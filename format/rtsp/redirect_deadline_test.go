package rtsp

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func TestManualKeepaliveWriterBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := keepalivePipe(t, false, time.Second)
		c.RtspTimeout = time.Second
		if err := c.SendRtpKeepalive(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		c.conn.wmu.Lock()
		release := time.AfterFunc(2*time.Second, c.conn.wmu.Unlock)
		defer func() {
			if release.Stop() {
				c.conn.wmu.Unlock()
			}
		}()
		start := time.Now()
		err := c.SendRtpKeepalive()
		if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != time.Second || c.conn.cseq != 0 {
			t.Fatalf("manual OPTIONS: %v after %v, CSeq %d", err, time.Since(start), c.conn.cseq)
		}
	})
}

func TestRedirectRetirementDeadline(t *testing.T) {
	closed := make(chan struct{}, 2)
	hs := httptest.NewUnstartedServer(nil)
	hs.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed <- struct{}{}
		}
	}
	hs.StartTLS()
	defer hs.Close()
	roots := x509.NewCertPool()
	roots.AddCert(hs.Certificate())
	addr := hs.Listener.Addr().String()
	for _, mode := range []string{"writer", "tls"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := net.Pipe()
				defer b.Close()
				old := &connWithTimeout{Conn: a, ctx: t.Context()}
				u, _ := url.Parse("rtsps://camera/live")
				c := &Client{url: u, conn: old, tlsConfig: &tls.Config{RootCAs: roots}}
				defer c.Close()
				if mode == "tls" {
					// Finish the handshake, then leave close_notify blocked on the pipe.
					server := tls.Server(b, &tls.Config{Certificates: hs.TLS.Certificates})
					done := make(chan error, 1)
					go func() { done <- server.Handshake() }()
					client := tls.Client(a, &tls.Config{RootCAs: roots, ServerName: "example.com"})
					if err := client.Handshake(); err != nil {
						t.Fatal(err)
					}
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					old.Conn = client
				} else {
					old.wmu.Lock()
					release := time.AfterFunc(2*time.Second, old.wmu.Unlock)
					defer release.Stop()
				}
				res := Response{Headers: textproto.MIMEHeader{"Location": {"rtsps://" + addr + "/next"}}}
				start := time.Now()
				const remaining = 100 * time.Millisecond
				err := c.followRedirect(res, 0, start.Add(remaining))
				if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) != remaining || c.conn != old || !old.stopping.Load() {
					t.Fatalf("redirect: %v after %v, replaced=%v", err, time.Since(start), c.conn != old)
				}
			})
			select {
			case <-closed:
			case <-time.After(2 * time.Second):
				t.Fatal("replacement TLS connection left open")
			}
		})
	}
}
