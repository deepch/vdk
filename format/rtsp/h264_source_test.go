package rtsp

import (
	"bytes"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestH264SourceSwitch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		udp, syncAV bool
	}{
		{"TCP", false, false}, {"UDP", true, false}, {"TCP/SyncAV", false, true}, {"UDP/SyncAV", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient()
			if tc.syncAV {
				c = timelineClient()
			}
			c.setupIdx = []int{0, 1}
			c.streams[0].ssrc = new(atomic.Uint64)
			c.SkipErrRtpBlock = true
			if tc.udp {
				c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
				defer c.udp.close()
			}
			send := func(b, want []byte, id uint32) {
				t.Helper()
				p, ok, err := readRTPBlock(c, b)
				if err != nil || ok != (want != nil) || !bytes.Equal(p.Data, want) {
					t.Fatalf("seq %d: data %x, want %x, err %v", b[7], p.Data, want, err)
				}
				if got, ok := c.SSRC(0); !ok || got != id {
					t.Fatalf("SSRC %d,%v want %d", got, ok, id)
				}
			}
			// A rejected source must leave both a complete slice and a partial FU intact.
			f := fuA(idrSlice2, 2)
			send(block(0, 96, false, 1, 0, idrSlice1), nil, 0)
			parts := fuA(idrSlice2, 3)
			orphan := block(0, 96, true, 9, 0, parts[2])
			orphan[15] = 7
			send(orphan, nil, 0)
			send(block(0, 96, true, 2, 0, idrSlice2), avcc(idrSlice1, idrSlice2), 0)

			send(block(0, 96, false, 3, 10, idrSlice1), nil, 0)
			send(block(0, 96, false, 4, 10, f[0]), nil, 0)
			middle := block(0, 96, false, 5, 10, parts[1])
			middle[15] = 7
			send(middle, nil, 0)
			foreign := block(0, 96, true, 9, 0, idrSlice1)
			foreign[15] = 7
			foreign[4] = 0x40 // wrong RTP version
			send(foreign, nil, 0)
			foreign[4], foreign[5] = 0x80, 0x80|97 // wrong payload type
			send(foreign, nil, 0)
			bad := block(0, 96, true, 9, 0, []byte{1})
			bad[15] = 7
			bad[4] |= 0x10
			send(bad, nil, 0)
			bad[4] = 0x80
			send(bad, nil, 0)
			send(block(0, 96, true, 5, 10, f[1]), avcc(idrSlice1, idrSlice2), 0)
			send(block(0, 96, false, 6, 100, idrSlice1), nil, 0)
			b := block(0, 96, true, 7, 100, idrSlice2)
			b[15] = 7
			send(b, avcc(idrSlice2), 7)
			// A gap within B still drops the incomplete NAL, but the marker
			// closes any complete slices already assembled for this picture.
			for _, b := range [][]byte{
				block(0, 96, false, 8, 200, idrSlice1),
				block(0, 96, false, 9, 200, parts[0]),
			} {
				b[15] = 7
				send(b, nil, 7)
			}
			end := block(0, 96, true, 11, 200, parts[2])
			end[15] = 7
			send(end, avcc(idrSlice1), 7)
		})
	}
}

func TestH264SourceSwitchQueuedFrame(t *testing.T) {
	s := testClient().streams[0]
	for i, b := range [][]byte{
		block(0, 96, true, 1, 1, idrSlice1),
		block(0, 96, false, 2, 2, idrSlice1),
		block(0, 96, true, 3, 2, idrSlice2),
	} {
		if i < 2 {
			b[15] = 7
		}
		if err := s.handleRtpPacket(b[4:]); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.out) != 2 || !bytes.Equal(s.out[0].data, avcc(idrSlice1)) || !bytes.Equal(s.out[1].data, avcc(idrSlice2)) {
		t.Fatalf("frames %+v", s.out)
	}
}

func TestH264ForeignFUDeadline(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, syncAV := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				c := testClient()
				if syncAV {
					c = timelineClient()
				}
				c.RtspTimeout = time.Second
				p := &playback{blocks: make(chan []byte, 4)}
				c.conn = &connWithTimeout{}
				c.conn.playback.Store(p)
				if udp {
					c.udp = newUDPTransport(net.IPv4(127, 0, 0, 1))
					defer c.udp.close()
				}
				send := func(b []byte) {
					if udp {
						c.udp.packets <- udpPacket{stream: 0, data: b[4:]}
					} else {
						p.blocks <- b
					}
				}
				send(block(0, 96, false, 1, 1, idrSlice1))
				tail := block(0, 96, true, 2, 1, fuA(idrSlice2, 2)[1])
				tail[15] = 7
				go func() {
					for range 3 {
						time.Sleep(300 * time.Millisecond)
						send(tail)
					}
				}()
				start := time.Now()
				if _, err := c.readPacket(); err == nil || time.Since(start) != time.Second {
					t.Fatalf("udp=%v syncAV=%v elapsed=%v err=%v", udp, syncAV, time.Since(start), err)
				}
			})
		}
	}
}
