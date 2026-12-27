package rtsp

import (
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"github.com/pion/rtcp"
)

// RTCP feedback to the server (#36).

// stream returns the index in streams of track idx, the av.Packet.Idx of
// its packets and its index in Streams().
func (self *Client) stream(idx int8) (int, bool) {
	if idx < 0 || int(idx) >= len(self.setupIdx) {
		return 0, false
	}
	return self.setupIdx[idx], true
}

// WriteRTCP sends an RTCP packet, or a compound packet, to the server for
// track idx (the av.Packet.Idx of its packets): on the RTCP channel of the
// RTSP connection, or to the server's RTCP port over UDP. It may be called
// from another goroutine than ReadPacket.
func (self *Client) WriteRTCP(idx int8, data []byte) error {
	si, ok := self.stream(idx)
	if !ok {
		return fmt.Errorf("rtsp: no track %d", idx)
	}
	if len(data) < 4 || len(data) > 65535 || data[0]>>6 != 2 {
		return fmt.Errorf("rtsp: not an RTCP packet (%d bytes)", len(data))
	}
	if self.conn != nil && self.conn.stopping.Load() {
		return net.ErrClosed
	}
	if self.udp != nil {
		return self.udp.writeRTCP(si, data)
	}
	frame := make([]byte, 4, 4+len(data))
	frame[0], frame[1] = '$', self.channels[si].rtcp
	binary.BigEndian.PutUint16(frame[2:], uint16(len(data)))
	frame = append(frame, data...)
	self.conn.wmu.Lock()
	defer self.conn.wmu.Unlock()
	var deadline time.Time
	if self.RtspTimeout > 0 {
		deadline = time.Now().Add(self.RtspTimeout)
	}
	_, err := self.conn.write(frame, deadline)
	return err
}

// WritePacketRTCP marshals pkts and sends them as one compound packet
// with WriteRTCP:
//
//	ssrc, _ := client.SSRC(idx)
//	client.WritePacketRTCP(idx, &rtcp.PictureLossIndication{MediaSSRC: ssrc})
func (self *Client) WritePacketRTCP(idx int8, pkts ...rtcp.Packet) error {
	data, err := rtcp.Marshal(pkts)
	if err != nil {
		return err
	}
	return self.WriteRTCP(idx, data)
}

// SSRC returns the SSRC of the last RTP packet of track idx, the media
// SSRC of the feedback packets sent with WritePacketRTCP. ok is false
// before the first packet.
func (self *Client) SSRC(idx int8) (ssrc uint32, ok bool) {
	si, ok := self.stream(idx)
	if !ok || self.streams[si].ssrc == nil {
		return 0, false
	}
	v := self.streams[si].ssrc.Load()
	return uint32(v), v != 0
}
