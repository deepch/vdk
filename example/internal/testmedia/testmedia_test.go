package testmedia

import (
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/dvrip"
	"github.com/deepch/vdk/format/rtsp"
)

func readN(t *testing.T, d av.Demuxer, n int) ([]av.CodecData, []av.Packet) {
	t.Helper()
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	var pkts []av.Packet
	for len(pkts) < n {
		p, err := d.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, p)
	}
	return codecs, pkts
}

func TestRTSPServer(t *testing.T) {
	c, err := rtsp.DialTimeout(RTSPServer(t, RTSPOptions{}), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.RtspTimeout = 5 * time.Second
	codecs, pkts := readN(t, c, 140)
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.AAC {
		t.Fatalf("codecs %v", codecs)
	}
	v, a, k := Count(codecs, pkts)
	t.Logf("video %d audio %d keys %d last %v", v, a, k, pkts[len(pkts)-1].Time)
	if v < 45 || a < 80 || k < 5 {
		t.Fatal("too few packets")
	}
}

func TestDVRIPDevice(t *testing.T) {
	c, err := dvrip.DialTimeout(DVRIPDevice(t), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	codecs, pkts := readN(t, c, 60)
	if codecs[0].Type() != av.H264 {
		t.Fatalf("codecs %v", codecs)
	}
	v, a, k := Count(codecs, pkts)
	t.Logf("codecs %v video %d audio %d keys %d", codecs, v, a, k)
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.mp4", "a.ts", "a.flv", "a.mkv"} {
		codecs, pkts := ReadFile(t, WriteFile(t, dir, name))
		v, a, k := Count(codecs, pkts)
		t.Logf("%s: %v video %d audio %d keys %d", name, codecs, v, a, k)
		if v != 50 || k != 5 {
			t.Errorf("%s: video %d keys %d", name, v, k)
		}
	}
}
