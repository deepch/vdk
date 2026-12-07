package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/example/internal/testmedia"
)

func TestSchedule(t *testing.T) {
	s, err := parseSchedule("08:00-12:00, 22:00-06:00", "mon-fri")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hhmm string) time.Time {
		t0, _ := time.ParseInLocation("2006-01-02 15:04", day+" "+hhmm, time.Local)
		return t0
	}
	// 2026-12-07 is a Monday.
	tests := []struct {
		t      time.Time
		active bool
		until  time.Time
	}{
		{at("2026-12-07", "09:00"), true, at("2026-12-07", "12:00")},
		{at("2026-12-07", "12:00"), false, time.Time{}},
		{at("2026-12-07", "23:00"), true, at("2026-12-08", "06:00")},
		{at("2026-12-08", "05:59"), true, at("2026-12-08", "06:00")}, // Monday night
		{at("2026-12-07", "05:00"), false, time.Time{}},              // Sunday night
		{at("2026-12-12", "09:00"), false, time.Time{}},              // Saturday
	}
	for _, tt := range tests {
		until, ok := s.activeUntil(tt.t)
		if ok != tt.active || !until.Equal(tt.until) {
			t.Errorf("%v: active %v until %v, want %v %v", tt.t, ok, until, tt.active, tt.until)
		}
	}
	if got := s.nextStart(at("2026-12-07", "12:30")); !got.Equal(at("2026-12-07", "22:00")) {
		t.Errorf("next start %v", got)
	}
	if got := s.nextStart(at("2026-12-11", "23:00")); !got.Equal(at("2026-12-14", "08:00")) {
		t.Errorf("next start after Friday %v", got)
	}
	if _, err := parseSchedule("8-9", ""); err == nil {
		t.Error("bad window accepted")
	}
}

func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.mkv")
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	if err := record(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{Realtime: true, Loop: true}), path); err != nil {
		t.Fatal(err)
	}
	codecs, pkts := testmedia.ReadFile(t, path)
	if video, _, _ := testmedia.Count(codecs, pkts); video < 5 {
		t.Fatalf("%d frames", video)
	}
}
