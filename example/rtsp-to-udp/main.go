// Command rtsp-to-udp re-sends an RTSP camera as MPEG-TS over UDP, the way
// IPTV head-ends and many video walls and decoders expect it. Seven TS
// packets (1316 bytes) go in each datagram; the address may be unicast or
// multicast.
//
//	go run ./example/rtsp-to-udp -to 239.0.0.1:1234 rtsp://192.168.1.10/stream
//	ffplay udp://@239.0.0.1:1234
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/rtsp"
	"github.com/deepch/vdk/format/ts"
)

func main() {
	to := flag.String("to", "127.0.0.1:1234", "UDP destination host:port (unicast or multicast)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: rtsp-to-udp [-to host:port] rtsp://...")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.Arg(0), *to); err != nil {
		log.Fatal(err)
	}
}

// datagrams collects TS packets and sends them 7 at a time.
type datagrams struct {
	conn *net.UDPConn
	buf  []byte
}

const tsPacket, perDatagram = 188, 7

func (d *datagrams) Write(b []byte) (int, error) {
	d.buf = append(d.buf, b...)
	for len(d.buf) >= tsPacket*perDatagram {
		if err := d.send(d.buf[:tsPacket*perDatagram]); err != nil {
			return 0, err
		}
		d.buf = d.buf[tsPacket*perDatagram:]
	}
	return len(b), nil
}

// flush sends what is left, so a frame does not wait for the next one.
func (d *datagrams) flush() error {
	if len(d.buf) == 0 {
		return nil
	}
	err := d.send(d.buf)
	d.buf = d.buf[:0]
	return err
}

// send writes one datagram. When nobody listens on a unicast address the
// kernel answers with ICMP "port unreachable" and the next write on the
// connected socket fails with ECONNREFUSED; UDP streaming carries on, so
// the receiver can start (or restart) at any time.
func (d *datagrams) send(b []byte) error {
	_, err := d.conn.Write(b)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	return err
}

func run(ctx context.Context, url, to string) error {
	addr, err := net.ResolveUDPAddr("udp", to)
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		return err
	}
	defer conn.Close()

	src, err := rtsp.DialTimeout(url, 5*time.Second)
	if err != nil {
		return err
	}
	defer src.Close()
	src.RtspTimeout = 10 * time.Second
	defer context.AfterFunc(ctx, func() { src.Close() })()
	streams, err := src.Streams()
	if err != nil {
		return err
	}
	idx := make([]int8, len(streams))
	var keep []av.CodecData
	for i, s := range streams {
		idx[i] = -1
		if slices.Contains(ts.CodecTypes, s.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, s)
		} else {
			log.Printf("track %d: %v is not supported in MPEG-TS, dropped", i, s.Type())
		}
	}

	out := &datagrams{conn: conn}
	mux := ts.NewMuxer(out)
	if err := mux.WriteHeader(keep); err != nil {
		return err
	}
	log.Printf("sending MPEG-TS to udp://%s", addr)
	started := false
	for {
		pkt, err := src.ReadPacket()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if !started && !pkt.IsKeyFrame {
			continue // receivers can only start decoding at a key frame
		}
		started = true
		pkt.Idx = idx[pkt.Idx]
		if err := mux.WritePacket(pkt); err != nil {
			return err
		}
		if err := out.flush(); err != nil {
			return err
		}
	}
}
