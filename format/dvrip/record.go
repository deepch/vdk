package dvrip

import (
	"context"
	"io"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mkv"
)

// Record writes the stream to w as Matroska with mkv.NewMuxer. A
// seekable w (such as *os.File) gets a complete file with Cues and a
// duration. Any other w (a pipe, an HTTP response) gets a live stream
// with every packet flushed as it is written.
//
// The recording starts at the next video key frame, with time 0. It runs
// until the device ends the stream (Record returns nil), ctx is done
// (ctx.Err()), the codec data changes (ErrCodecDataChange), or an error.
// In every case the Matroska trailer is written when the header was.
//
// Matroska cannot change tracks mid-file, so after ErrCodecDataChange
// call Record again with a new w: it starts with the frame that carried
// the change. After ctx is done the client is interrupted, possibly
// mid-message, and must be closed. ctx does not interrupt a blocked
// write to w.
//
//	f, _ := os.Create("cam.mkv")
//	err := c.Record(ctx, f)
func (c *Client) Record(ctx context.Context, w io.Writer) (err error) {
	stop := c.interruptOn(ctx)
	defer func() {
		if !stop() {
			err = ctx.Err()
		}
	}()

	streams, err := c.Streams()
	if err != nil {
		return err
	}
	m := mkv.NewMuxer(w)
	if err = m.WriteHeader(streams); err != nil {
		return err
	}
	err = c.copyPackets(m)
	if err == io.EOF {
		err = nil
	}
	if terr := m.WriteTrailer(); err == nil {
		err = terr
	}
	return err
}

// copyPackets writes packets from the first video key frame on, with
// times relative to it.
func (c *Client) copyPackets(w av.PacketWriter) error {
	var (
		started bool
		base    av.Packet
	)
	for {
		pkt, err := c.ReadPacket()
		if err != nil {
			return err
		}
		if !started {
			if pkt.Idx != videoIdx || !pkt.IsKeyFrame {
				continue
			}
			started, base = true, pkt
		}
		if pkt.Time < base.Time {
			continue
		}
		pkt.Time -= base.Time
		if err = w.WritePacket(pkt); err != nil {
			return err
		}
	}
}
