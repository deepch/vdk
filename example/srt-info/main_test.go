package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	gosrt "github.com/datarhei/gosrt"
)

// TestRun serves a test clip from a local gosrt listener.
func TestRun(t *testing.T) {
	data, err := os.ReadFile("../../format/srt/testdata/h264_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := gosrt.Listen("srt", "127.0.0.1:0", gosrt.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		req, err := ln.Accept2()
		if err != nil {
			return
		}
		conn, err := req.Accept()
		if err != nil {
			return
		}
		for len(data) > 0 {
			n := min(1316, len(data))
			if _, err := conn.Write(data[:n]); err != nil {
				return
			}
			data = data[n:]
			time.Sleep(time.Millisecond)
		}
		time.Sleep(time.Second)
		conn.Close()
	}()

	var out bytes.Buffer
	if err := run(&out, "srt://"+ln.Addr().String()+"?streamid=read:test", 1000, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`stream id "read:test"`, "track 0: H264 160x120", "track 1: AAC 48000 Hz, 1 ch", "key frames (GOP ~", "stream ended"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	t.Log(out.String())
}
