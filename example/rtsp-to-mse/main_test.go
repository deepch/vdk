package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

func TestRun(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), ln)
	}()

	conn, br, _, err := ws.Dial(context.Background(), "ws://"+ln.Addr().String()+"/ws")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	// Frames the server sent right after the handshake (the codecs and the
	// init segment) can already be in br; read them from there first.
	var rw io.ReadWriter = conn
	if br != nil {
		rw = struct {
			io.Reader
			io.Writer
		}{io.MultiReader(br, conn), conn}
	}
	read := func() ([]byte, ws.OpCode) {
		b, op, err := wsutil.ReadServerData(rw)
		if err != nil {
			t.Fatal(err)
		}
		return b, op
	}
	if b, op := read(); op != ws.OpText || !strings.HasPrefix(string(b), "avc1.42C00B,mp4a.40.2") {
		t.Fatalf("codecs message %q (op %v)", b, op)
	}
	if b, _ := read(); !bytes.Contains(b, []byte("moov")) {
		t.Fatal("no init segment")
	}
	for i := 0; i < 5; i++ {
		if b, op := read(); op != ws.OpBinary || !bytes.Contains(b, []byte("moof")) {
			t.Fatalf("fragment %d: op %v", i, op)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
