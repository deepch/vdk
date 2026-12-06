package pubsub

import (
	"io"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
)

var streams = []av.CodecData{h264parser.CodecData{}, codec.NewPCMAlawCodecData()}

func video(n int, key bool) av.Packet {
	return av.Packet{Idx: 0, IsKeyFrame: key, Time: time.Duration(n) * time.Millisecond, Data: []byte{byte(n)}}
}

func audio(n int) av.Packet {
	return av.Packet{Idx: 1, Time: time.Duration(n) * time.Millisecond, Data: []byte{byte(n)}}
}

// write pushes GOPs of size gop (key frame first) numbered from 0.
func write(q *Queue, from, to, gop int) {
	for i := from; i < to; i++ {
		q.WritePacket(video(i, i%gop == 0))
	}
}

func read(t *testing.T, c *QueueCursor) av.Packet {
	t.Helper()
	done := make(chan av.Packet, 1)
	go func() {
		p, err := c.ReadPacket()
		if err != nil {
			t.Error(err)
		}
		done <- p
	}()
	select {
	case p := <-done:
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("ReadPacket blocked")
		return av.Packet{}
	}
}

func TestBufferStartsAtKeyFrame(t *testing.T) {
	q := NewQueue()
	q.SetMaxGopCount(1)
	q.WriteHeader(streams)
	write(q, 0, 23, 10) // GOPs at 0, 10, 20
	if p := read(t, q.Oldest()); !p.IsKeyFrame || p.Data[0] != 20 {
		t.Fatalf("oldest = %d key=%v, want key frame 20", p.Data[0], p.IsKeyFrame)
	}
	q.SetMaxGopCount(2)
	write(q, 23, 35, 10) // key at 30
	if p := read(t, q.Oldest()); p.Data[0] != 20 {
		t.Fatalf("with two GOPs oldest = %d, want 20", p.Data[0])
	}
}

func TestDelayedGopCountStartsAtKeyFrame(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	write(q, 0, 15, 10)
	c := q.DelayedGopCount(1)
	if p := read(t, c); p.Data[0] != 10 || !p.IsKeyFrame {
		t.Fatalf("first = %d, want key frame 10", p.Data[0])
	}
	if p := read(t, c); p.Data[0] != 11 {
		t.Fatalf("second = %d, want 11", p.Data[0])
	}
}

func TestDelayedGopCountWaitsForKeyFrame(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	write(q, 1, 5, 100) // no key frame yet
	c := q.DelayedGopCount(1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		q.WritePacket(audio(5))
		q.WritePacket(video(6, false))
		q.WritePacket(video(100, true))
	}()
	if p := read(t, c); p.Data[0] != 100 {
		t.Fatalf("first = %d, want key frame 100", p.Data[0])
	}
}

func TestSlowReaderJumpsToKeyFrame(t *testing.T) {
	q := NewQueue()
	q.SetMaxGopCount(1)
	q.WriteHeader(streams)
	write(q, 0, 3, 10)
	c := q.Oldest()
	read(t, c) // at 1 now
	write(q, 3, 25, 10)
	if p := read(t, c); p.Data[0] != 20 || !p.IsKeyFrame {
		t.Fatalf("after overrun got %d, want key frame 20", p.Data[0])
	}
}

func TestAudioOnlyIsBounded(t *testing.T) {
	q := NewQueue()
	q.SetMaxPackets(10)
	q.WriteHeader([]av.CodecData{codec.NewPCMAlawCodecData()})
	for i := 0; i < 100; i++ {
		q.WritePacket(av.Packet{Idx: 0, Data: []byte{byte(i)}})
	}
	if q.buf.Count != 10 {
		t.Fatalf("buffer holds %d packets, want 10", q.buf.Count)
	}
	if p := read(t, q.Oldest()); p.Data[0] != 90 {
		t.Fatalf("oldest = %d, want 90", p.Data[0])
	}
}

func TestLongGopIsBounded(t *testing.T) {
	q := NewQueue()
	q.SetMaxPackets(50)
	q.WriteHeader(streams)
	write(q, 0, 200, 1000) // one endless GOP
	if q.buf.Count > 50 {
		t.Fatalf("buffer holds %d packets", q.buf.Count)
	}
	c := q.DelayedGopCount(1)
	q.WritePacket(video(201, false))
	q.WritePacket(video(202, true))
	if p := read(t, c); !p.IsKeyFrame {
		t.Fatal("cursor started without a key frame")
	}
}

func TestLongGopTrimKeepsReaders(t *testing.T) {
	q := NewQueue()
	q.SetMaxPackets(10)
	q.WriteHeader(streams)
	write(q, 0, 5, 1000)
	c := q.Oldest()
	for i := 0; i < 3; i++ {
		read(t, c) // at 3
	}
	write(q, 5, 12, 1000) // trims 0 and 1 only
	if p := read(t, c); p.Data[0] != 3 {
		t.Fatalf("reader inside the GOP got %d, want 3", p.Data[0])
	}
}

func TestCursorBeforeHeader(t *testing.T) {
	q := NewQueue()
	c := q.DelayedGopCount(1)
	q.WriteHeader(streams)
	q.WritePacket(video(1, false))
	q.WritePacket(video(2, true))
	if p := read(t, c); p.Data[0] != 2 {
		t.Fatalf("got %d, want key frame 2", p.Data[0])
	}
	a := NewQueue()
	ac := a.DelayedGopCount(1)
	a.WriteHeader([]av.CodecData{codec.NewPCMAlawCodecData()})
	a.WritePacket(av.Packet{Idx: 0, Data: []byte{9}})
	if p := read(t, ac); p.Data[0] != 9 {
		t.Fatal("audio-only cursor waited for a key frame")
	}
}

func TestCodecChangeDropsBuffer(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	write(q, 0, 5, 10)
	c := q.Oldest()
	read(t, c)
	q.WriteHeader(streams)
	q.WritePacket(video(50, false))
	q.WritePacket(video(60, true))
	if p := read(t, c); p.Data[0] != 60 {
		t.Fatalf("after codec change got %d, want key frame 60", p.Data[0])
	}

	// A reader that was already waiting at the tail must not get the
	// P-frames of the new codecs either.
	live := q.Latest()
	q.WriteHeader(streams)
	q.WritePacket(video(70, false))
	q.WritePacket(video(80, true))
	if p := read(t, live); p.Data[0] != 80 {
		t.Fatalf("waiting reader got %d after codec change, want key frame 80", p.Data[0])
	}
}

func TestDelayedGopCountZeroWaitsForNextKeyFrame(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	write(q, 0, 5, 10)
	c := q.DelayedGopCount(0)
	q.WritePacket(video(5, false))
	q.WritePacket(video(10, true))
	if p := read(t, c); p.Data[0] != 10 {
		t.Fatalf("got %d, want the next key frame 10", p.Data[0])
	}
}

func TestCursorCloseUnblocks(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	c := q.Latest()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := c.ReadPacket(); err != io.EOF {
			t.Errorf("err = %v, want EOF", err)
		}
	}()
	time.Sleep(20 * time.Millisecond)
	c.Close()
	c.Close()
	wg.Wait()
	// Other cursors are not affected.
	other := q.Latest()
	q.WritePacket(video(1, true))
	if p := read(t, other); p.Data[0] != 1 {
		t.Fatal("other cursor broken")
	}
}

func TestQueueCloseEndsReaders(t *testing.T) {
	q := NewQueue()
	q.WriteHeader(streams)
	q.WritePacket(video(0, true))
	c := q.Oldest()
	q.Close()
	if p := read(t, c); p.Data[0] != 0 {
		t.Fatal("buffered packet lost on close")
	}
	if _, err := c.ReadPacket(); err != io.EOF {
		t.Fatalf("err = %v, want EOF", err)
	}
	empty := NewQueue()
	empty.Close()
	if _, err := empty.Latest().Streams(); err != io.EOF {
		t.Fatalf("Streams on closed queue: %v", err)
	}
}
