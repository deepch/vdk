package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av/pubsub"
	"github.com/deepch/vdk/example/internal/testmedia"
)

// The fake camera sends its clip once and then falls silent: the program
// must notice, reconnect, and keep the timeline going.
func TestReconnect(t *testing.T) {
	var mu sync.Mutex
	var logs []string
	cfg := config{
		stall:      300 * time.Millisecond,
		minBackoff: 10 * time.Millisecond,
		maxBackoff: 50 * time.Millisecond,
		logf: func(f string, a ...any) {
			mu.Lock()
			logs = append(logs, fmt.Sprintf(f, a...))
			mu.Unlock()
		},
	}
	queue := pubsub.NewQueue()
	queue.SetMaxGopCount(100)
	queue.SetMaxPackets(10000)
	cursor := queue.Oldest()
	ctx, cancel := context.WithCancel(context.Background())
	go run(ctx, testmedia.RTSPServer(t, testmedia.RTSPOptions{NoAudio: true}), cfg, queue)

	var prev time.Duration
	keys := 0
	for keys < 12 { // more than the 5 key frames of one session
		pkt, err := cursor.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if pkt.Time < prev {
			t.Fatalf("time went back from %v to %v", prev, pkt.Time)
		}
		prev = pkt.Time
		if pkt.IsKeyFrame {
			keys++
		}
	}
	cancel()
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(strings.Join(logs, "\n"), "no packets; reconnecting"); n < 2 {
		t.Fatalf("%d stall reconnects in\n%s", n, strings.Join(logs, "\n"))
	}
}
