package rtspv2

import (
	"bytes"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

func TestCodecDataSnapshot(t *testing.T) {
	c := newTestClient(av.H264)
	c.Signals = make(chan int, 128)
	c.CodecData = []av.CodecData{codec.NewPCMAlawCodecData(), h264parser.CodecData{}, h264parser.CodecData{}}
	sps, pps := bytes.Clone(testSPS), bytes.Clone(testPPS)
	c.CodecUpdateSPS(sps)
	c.CodecUpdatePPS(pps)
	c.CodecUpdatePPS(pps)
	if len(c.Signals) != 1 || <-c.Signals != SignalCodecUpdate {
		t.Fatal("expected one complete, changed configuration")
	}
	old := c.CodecDataSnapshot()
	old[0] = nil
	clear(sps)
	clear(pps)
	pps2 := append(bytes.Clone(testPPS), 1)
	var wg sync.WaitGroup
	wg.Go(func() { c.CodecUpdateSPS(testSPS2) })
	wg.Go(func() { c.CodecUpdatePPS(pps2) })
	for range 100 {
		snap := c.CodecDataSnapshot()
		a, b := snap[1].(h264parser.CodecData), snap[2].(h264parser.CodecData)
		if snap[0].Type() != av.PCM_ALAW || !bytes.Equal(a.Record, b.Record) {
			t.Fatal("inconsistent tracks")
		}
	}
	wg.Wait()
	if len(c.Signals) != 2 || <-c.Signals != SignalCodecUpdate || <-c.Signals != SignalCodecUpdate {
		t.Fatal("missing updates")
	}
	first := old[1].(h264parser.CodecData)
	latest := c.CodecDataSnapshot()[1].(h264parser.CodecData)
	if !bytes.Equal(first.SPS(), testSPS) || !bytes.Equal(first.PPS(), testPPS) ||
		!bytes.Equal(latest.SPS(), testSPS2) || !bytes.Equal(latest.PPS(), pps2) {
		t.Fatal("changed snapshot or lost update")
	}
}

func TestCodecSnapshotHEVC(t *testing.T) {
	c := newTestClient(av.H265)
	c.Signals = make(chan int, 4)
	vps, _ := hex.DecodeString("40010c01ffff01600000030090000003000003005dba0240")
	sps, _ := hex.DecodeString("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	pps, _ := hex.DecodeString("4401c172b44240")
	c.CodecUpdateSPS(sps)
	c.CodecUpdatePPS(pps)
	if len(c.CodecDataSnapshot()) != 0 || len(c.Signals) != 0 {
		t.Fatal("published incomplete HEVC configuration")
	}
	c.CodecUpdateVPS(vps)
	first := c.CodecDataSnapshot()[0].(h265parser.CodecData)
	vps[3]++
	c.CodecUpdateVPS(vps)
	latest := c.CodecDataSnapshot()[0].(h265parser.CodecData)
	if len(c.Signals) != 2 || bytes.Equal(first.VPS(), latest.VPS()) || !bytes.Equal(latest.VPS(), vps) {
		t.Fatal("VPS update aliased old snapshot")
	}
}

func TestCodecSnapshotBlockedSignal(t *testing.T) {
	c := newTestClient(av.H264)
	c.Signals = make(chan int, 1)
	c.done = make(chan struct{})
	c.streamDone = make(chan struct{})
	close(c.streamDone)
	c.CodecUpdateSPS(testSPS)
	c.CodecUpdatePPS(testPPS)
	finished := make(chan struct{})
	go func() { defer close(finished); c.CodecUpdateSPS(testSPS2) }()
	published := make(chan struct{})
	go func() {
		for !bytes.Equal(c.CodecDataSnapshot()[0].(h264parser.CodecData).SPS(), testSPS2) {
			time.Sleep(time.Millisecond)
		}
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(2 * time.Second):
		c.Close()
		t.Fatal("snapshot blocked behind full Signals")
	}
	closeWithin(t, c, time.Second)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock update")
	}
	if !bytes.Equal(c.CodecDataSnapshot()[0].(h264parser.CodecData).SPS(), testSPS2) {
		t.Fatal("snapshot lost after Close")
	}
}
