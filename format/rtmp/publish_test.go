package rtmp

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/flv"
)

// readFLV converts a test clip to FLV with ffmpeg and demuxes it with
// vdk, which also checks that vdk reads ffmpeg's Enhanced RTMP H.265.
func readFLV(t *testing.T, src string) ([]av.CodecData, []av.Packet) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.flv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-r", "25", "-i", src, "-i", "../hls/testdata/test.aac",
		"-c", "copy", "-f", "flv", path).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg cannot write the FLV: %v %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d := flv.NewDemuxer(bytes.NewReader(data))
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	var pkts []av.Packet
	for {
		p, err := d.ReadPacket()
		if err != nil {
			break
		}
		pkts = append(pkts, p)
	}
	return codecs, pkts
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestPublishToFFmpeg publishes H.264 and H.265 (Enhanced RTMP) with AAC
// to ffmpeg acting as an RTMP server.
func TestPublishToFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	for _, tc := range []struct{ src, codec string }{
		{"../hls/testdata/test.h264", "h264"},
		{"../fmp4/testdata/test.h265", "hevc"},
	} {
		t.Run(tc.codec, func(t *testing.T) {
			codecs, pkts := readFLV(t, tc.src)
			if len(codecs) != 2 {
				t.Fatalf("codecs %v", codecs)
			}
			got, video := publishToFFmpeg(t, codecs, pkts)
			want := fmt.Sprintf("%s,%d", tc.codec, video)
			if len(got) != 2 || got[0] != want || !strings.HasPrefix(got[1], "aac,") {
				t.Fatalf("received %q, want %s and aac", got, want)
			}
		})
	}
}

// publishToFFmpeg publishes the packets, looped for at least 2 s in real
// time, to ffmpeg acting as an RTMP server, and returns what ffprobe says
// about the received file (codec_name,nb_read_frames per stream) and the
// number of video frames sent.
func publishToFFmpeg(t *testing.T, codecs []av.CodecData, pkts []av.Packet) ([]string, int) {
	t.Helper()
	url := fmt.Sprintf("rtmp://127.0.0.1:%d/live/test", freePort(t))
	out := filepath.Join(t.TempDir(), "out.flv")
	srv := exec.Command("ffmpeg", "-v", "error", "-listen", "1", "-timeout", "10", "-f", "flv", "-i", url, "-c", "copy", out)
	var stderr bytes.Buffer
	srv.Stderr = &stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var conn *Conn
	var err error
	for i := 0; i < 50; i++ {
		if conn, err = DialTimeout(url, time.Second); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	// at least 2 s, in real time, so that ffmpeg finishes probing
	// before the connection ends
	var clipLen time.Duration
	for _, p := range pkts {
		clipLen = max(clipLen, p.Time+40*time.Millisecond)
	}
	video := 0
	start := time.Now()
	for offset := time.Duration(0); offset < 2*time.Second; offset += clipLen {
		for _, p := range pkts {
			p.Time += offset
			time.Sleep(time.Until(start.Add(p.Time)))
			if err := conn.WritePacket(p); err != nil {
				t.Fatal(err)
			}
			if p.Idx == 0 {
				video++
			}
		}
	}
	if conn.TxBytes() < 10000 || conn.RxBytes() == 0 {
		t.Errorf("TxBytes %d, RxBytes %d", conn.TxBytes(), conn.RxBytes())
	}
	conn.WriteTrailer()
	conn.Close()
	done := make(chan error, 1)
	go func() { done <- srv.Wait() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		srv.Process.Kill()
		t.Fatalf("ffmpeg did not finish: %s", stderr.String())
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-show_entries",
		"stream=codec_name,nb_read_frames", "-of", "csv=p=0", out).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v %s (server: %s)", err, probe, stderr.String())
	}
	return strings.Fields(strings.TrimSpace(string(probe))), video
}

func TestParseURL(t *testing.T) {
	for in, want := range map[string]string{
		"rtmp://example.com/live/key":       "example.com:1935",
		"rtmps://example.com/live/key":      "example.com:443",
		"rtmps://example.com:8443/live/key": "example.com:8443",
		"rtmp://127.0.0.1:19350/app/stream": "127.0.0.1:19350",
	} {
		u, err := ParseURL(in)
		if err != nil || u.Host != want {
			t.Errorf("ParseURL(%q) = %v, %v; want host %s", in, u, err, want)
		}
	}
}
