package rtsp

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// tlsServer is an RTSPS server that answers OPTIONS.
func tlsServer(t *testing.T) (addr string, roots *x509.CertPool) {
	t.Helper()
	// Borrow the self-signed certificate of an httptest TLS server.
	hs := httptest.NewTLSServer(nil)
	t.Cleanup(hs.Close)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: hs.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := textproto.NewReader(bufio.NewReader(c))
				line, err := r.ReadLine()
				if err != nil || !strings.HasPrefix(line, "OPTIONS rtsps://") {
					return
				}
				hdr, _ := r.ReadMIMEHeader()
				fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\nPublic: OPTIONS, DESCRIBE\r\n\r\n", hdr.Get("Cseq"))
			}()
		}
	}()
	roots = x509.NewCertPool()
	roots.AddCert(hs.Certificate())
	return ln.Addr().String(), roots
}

func TestRTSPS(t *testing.T) {
	addr, roots := tlsServer(t)
	uri := "rtsps://" + addr + "/cam"

	// A self-signed certificate is rejected by default.
	if c, err := DialTimeout(uri, 2*time.Second); err == nil {
		c.Close()
		t.Fatal("self-signed certificate accepted")
	}

	for name, cfg := range map[string]*tls.Config{
		"trusted root": {RootCAs: roots, ServerName: "example.com"},
		"skip verify":  {InsecureSkipVerify: true},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := DialTLSTimeout(uri, 2*time.Second, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.RtspTimeout = 2 * time.Second
			if err := c.Options(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
