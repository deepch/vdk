package rtmp

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
)

// g711Clip is H.264 from the test clip with 20 ms G.711 packets (160
// bytes) over the same time span instead of its AAC track.
func g711Clip(t *testing.T, typ av.CodecType) ([]av.CodecData, []av.Packet) {
	codecs, pkts := readFLV(t, "../hls/testdata/test.h264")
	var video []av.Packet
	var end time.Duration
	for _, p := range pkts {
		if p.Idx == 0 {
			video = append(video, p)
			end = max(end, p.Time)
		}
	}
	var audio []av.Packet
	for tm := time.Duration(0); tm <= end; tm += 20 * time.Millisecond {
		b := make([]byte, 160)
		for i := range b {
			b[i] = byte(len(audio) + i)
		}
		audio = append(audio, av.Packet{Idx: 1, Data: b, Time: tm})
	}
	acd := codec.NewPCMAlawCodecData()
	if typ == av.PCM_MULAW {
		acd = codec.NewPCMMulawCodecData()
	}
	pkts = nil
	for len(video) > 0 || len(audio) > 0 {
		if len(audio) > 0 && (len(video) == 0 || audio[0].Time < video[0].Time) {
			pkts, audio = append(pkts, audio[0]), audio[1:]
		} else {
			pkts, video = append(pkts, video[0]), video[1:]
		}
	}
	return []av.CodecData{codecs[0], acd}, pkts
}

// TestG711Loopback publishes H.264 + G.711 from a vdk client to a vdk
// server and checks the server reads the same audio.
func TestG711Loopback(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	for _, typ := range []av.CodecType{av.PCM_ALAW, av.PCM_MULAW} {
		t.Run(typ.String(), func(t *testing.T) {
			codecs, pkts := g711Clip(t, typ)
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			type result struct {
				streams []av.CodecData
				audio   []av.Packet
				err     error
			}
			done := make(chan result, 1)
			go func() {
				var r result
				defer func() { done <- r }()
				nc, err := l.Accept()
				if err != nil {
					r.err = err
					return
				}
				conn := NewConn(nc)
				conn.isserver = true
				defer conn.Close()
				srv := &Server{HandlePublish: func(c *Conn) {
					if r.streams, r.err = c.Streams(); r.err != nil {
						return
					}
					for {
						p, err := c.ReadPacket()
						if err != nil {
							return
						}
						if p.Idx == 1 {
							r.audio = append(r.audio, p)
						}
					}
				}}
				if err := srv.handleConn(conn); err != nil && r.err == nil {
					r.err = err
				}
			}()
			c, err := DialTimeout(fmt.Sprintf("rtmp://%s/live/test", l.Addr()), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.WriteHeader(codecs); err != nil {
				t.Fatal(err)
			}
			var sent []av.Packet
			for _, p := range pkts {
				if err := c.WritePacket(p); err != nil {
					t.Fatal(err)
				}
				if p.Idx == 1 {
					sent = append(sent, p)
				}
			}
			c.WriteTrailer()
			// The publish client does not read the server's onStatus.
			// Close aborts the socket and the server loses what it has
			// not read yet. CloseWrite finishes the stream instead.
			tcp, ok := c.NetConn().(*net.TCPConn)
			if !ok {
				t.Fatal("publish conn is not TCP")
			}
			if err := tcp.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			var r result
			select {
			case r = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("server did not finish")
			}
			c.Close()
			if r.err != nil {
				t.Fatal(r.err)
			}
			if len(r.streams) != 2 || r.streams[1].Type() != typ {
				t.Fatalf("server streams %v", r.streams)
			}
			if len(r.audio) != len(sent) {
				t.Fatalf("server read %d audio packets, sent %d", len(r.audio), len(sent))
			}
			for i := range sent {
				if string(r.audio[i].Data) != string(sent[i].Data) || r.audio[i].Time != sent[i].Time {
					t.Fatalf("audio packet %d differs", i)
				}
			}
		})
	}
}

// TestG711PublishToFFmpeg publishes H.264 + G.711 to ffmpeg as the RTMP
// server: ffmpeg must take the audio as pcm_alaw / pcm_mulaw.
func TestG711PublishToFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	for typ, name := range map[av.CodecType]string{av.PCM_ALAW: "pcm_alaw", av.PCM_MULAW: "pcm_mulaw"} {
		t.Run(name, func(t *testing.T) {
			codecs, pkts := g711Clip(t, typ)
			got, video := publishToFFmpeg(t, codecs, pkts)
			want := fmt.Sprintf("h264,%d", video)
			if len(got) != 2 || got[0] != want || !strings.HasPrefix(got[1], name+",") {
				t.Fatalf("received %q, want %s and %s", got, want, name)
			}
		})
	}
}

// TestG711FromFFmpeg has ffmpeg publish H.264 + G.711 to a vdk server.
func TestG711FromFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	for typ, name := range map[av.CodecType]string{av.PCM_ALAW: "pcm_alaw", av.PCM_MULAW: "pcm_mulaw"} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			pub := exec.Command("ffmpeg", "-v", "error", "-r", "25", "-i", "../hls/testdata/test.h264",
				"-f", "lavfi", "-t", "2", "-i", "sine=frequency=440:sample_rate=8000",
				"-c:v", "copy", "-c:a", name, "-ac", "1", "-f", "flv", fmt.Sprintf("rtmp://%s/live/test", l.Addr()))
			out := &strings.Builder{}
			pub.Stderr = out
			if err := pub.Start(); err != nil {
				t.Fatal(err)
			}
			defer pub.Wait()
			nc, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			conn := NewConn(nc)
			conn.isserver = true
			defer conn.Close()
			var streams []av.CodecData
			var samples int
			srv := &Server{HandlePublish: func(c *Conn) {
				if streams, err = c.Streams(); err != nil {
					return
				}
				for {
					p, err := c.ReadPacket()
					if err != nil {
						return
					}
					if int(p.Idx) < len(streams) && streams[p.Idx].Type() == typ {
						samples += len(p.Data)
					}
				}
			}}
			srv.handleConn(conn)
			if err != nil {
				t.Fatalf("%v (ffmpeg: %s)", err, out)
			}
			if len(streams) != 2 || streams[0].Type() != av.H264 || streams[1].Type() != typ {
				t.Fatalf("streams %v (ffmpeg: %s)", streams, out)
			}
			if samples != 8000*2 {
				t.Fatalf("%d audio samples (ffmpeg: %s)", samples, out)
			}
		})
	}
}
