package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestMonitor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	good := testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true})
	bad := "rtsp://" + testmedia.FreeAddr(t) + "/nothing"
	m := start(ctx, []string{"good=" + good, "bad=" + bad})

	var st []Status
	for i := 0; i < 100; i++ {
		time.Sleep(50 * time.Millisecond)
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, httptest.NewRequest("GET", "/status", nil))
		st = nil
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if len(st) == 2 && st[1].Up && st[1].FPS > 0 && st[0].Error != "" {
			break
		}
	}
	if len(st) != 2 || st[0].Name != "bad" || st[0].Up || !st[1].Up || st[1].FPS < 15 {
		t.Fatalf("status %+v", st)
	}
	var out bytes.Buffer
	m.print(&out)
	if !strings.Contains(out.String(), "good    up") || !strings.Contains(out.String(), "H264 160x96, AAC") {
		t.Errorf("table:\n%s", out.String())
	}
}
