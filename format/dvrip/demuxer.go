package dvrip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// ErrCodecDataChange is returned by ReadPacket when the device changes
// its video parameters. Streams returns the new codec data; the packet
// that carried the change is returned by the next ReadPacket.
var ErrCodecDataChange = errors.New("dvrip: codec data change")

const (
	videoIdx = 0
	audioIdx = 1

	defaultFPS     = 25
	g711SampleRate = 8000
)

// demuxer turns frames into packets and tracks codec data. Video is
// stream 0, audio (when present) stream 1. Video packets are AVCC
// (4 byte length prefixed NAL units) like in the rest of vdk.
type demuxer struct {
	disableAudio bool

	video         av.CodecData
	videoType     av.CodecType
	vps, sps, pps []byte
	changed       bool

	audio     av.CodecData
	noAudio   bool // probing ended without audio
	audioTime time.Duration
	audioOn   bool

	fps       int
	videoTime time.Duration
	started   bool // a key frame was emitted
}

func (d *demuxer) streams() []av.CodecData {
	if d.video == nil {
		return nil
	}
	s := []av.CodecData{d.video}
	if d.audio != nil {
		s = append(s, d.audio)
	}
	return s
}

// endProbe freezes the stream set: audio found later is dropped.
func (d *demuxer) endProbe() {
	if d.audio == nil {
		d.noAudio = true
	}
	d.changed = false
}

// handle converts a frame into a packet. ok is false for frames that do
// not produce one.
func (d *demuxer) handle(f *frame) (pkt av.Packet, ok bool) {
	switch {
	case f.isVideo():
		return d.handleVideo(f)
	case f.Kind == frameAudio:
		return d.handleAudio(f)
	}
	return
}

func (d *demuxer) handleVideo(f *frame) (pkt av.Packet, ok bool) {
	if f.Kind == frameVideoI {
		if f.FPS > 0 {
			d.fps = f.FPS
		}
		switch f.Media {
		case mediaH264:
			d.setVideoType(av.H264)
		case mediaH265:
			d.setVideoType(av.H265)
		default:
			// MPEG-4 and unknown codecs are not supported.
			d.setVideoType(0)
		}
	}
	if d.videoType == 0 {
		return
	}
	data, key := d.parseNALUs(f.Data)
	if d.video == nil || d.video.Type() != d.videoType || len(data) == 0 || (!d.started && !key) {
		return
	}
	d.started = true
	fps := d.fps
	if fps <= 0 {
		fps = defaultFPS
	}
	pkt = av.Packet{
		Idx:        videoIdx,
		IsKeyFrame: key,
		Time:       d.videoTime,
		Duration:   time.Second / time.Duration(fps),
		Data:       data,
	}
	d.videoTime += pkt.Duration
	return pkt, true
}

func (d *demuxer) setVideoType(t av.CodecType) {
	if t != d.videoType {
		d.videoType = t
		d.vps, d.sps, d.pps = nil, nil, nil
	}
}

// parseNALUs splits an Annex B frame, updates parameter sets and returns
// the slice NAL units in AVCC form.
func (d *demuxer) parseNALUs(b []byte) (avcc []byte, key bool) {
	var nalus [][]byte
	if d.videoType == av.H265 {
		nalus, _ = h265parser.SplitNALUs(b)
	} else {
		nalus, _ = h264parser.SplitNALUs(b)
	}
	vps, sps, pps := d.vps, d.sps, d.pps
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		var slice bool
		if d.videoType == av.H265 {
			switch t := (n[0] >> 1) & 0x3f; {
			case t == h265parser.NAL_UNIT_VPS:
				vps = n
			case t == h265parser.NAL_UNIT_SPS:
				sps = n
			case t == h265parser.NAL_UNIT_PPS:
				pps = n
			case t <= h265parser.NAL_UNIT_RESERVED_VCL31:
				slice = true
				key = key || (t >= h265parser.NAL_UNIT_CODED_SLICE_BLA_W_LP && t <= h265parser.NAL_UNIT_CODED_SLICE_CRA)
			}
		} else {
			switch t := n[0] & 0x1f; {
			case t == h264parser.NALU_SPS:
				sps = n
			case t == h264parser.NALU_PPS:
				pps = n
			case t >= 1 && t <= 5:
				slice = true
				key = key || t == 5
			}
		}
		if slice {
			avcc = binary.BigEndian.AppendUint32(avcc, uint32(len(n)))
			avcc = append(avcc, n...)
		}
	}
	d.updateVideo(vps, sps, pps)
	return
}

// updateVideo rebuilds the codec data when parameter sets change.
// Malformed parameter sets are ignored.
func (d *demuxer) updateVideo(vps, sps, pps []byte) {
	if d.video != nil && d.video.Type() == d.videoType &&
		bytes.Equal(vps, d.vps) && bytes.Equal(sps, d.sps) && bytes.Equal(pps, d.pps) {
		return
	}
	var (
		cd  av.CodecData
		err error
	)
	switch d.videoType {
	case av.H264:
		if len(sps) < 4 || len(pps) == 0 {
			return
		}
		cd, err = h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	case av.H265:
		if len(vps) == 0 || len(sps) < 6 || len(pps) == 0 {
			return
		}
		cd, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
	}
	if err != nil || cd == nil {
		return
	}
	d.vps, d.sps, d.pps = clone(vps), clone(sps), clone(pps)
	if d.video != nil {
		d.changed = true
	}
	d.video = cd
}

func (d *demuxer) handleAudio(f *frame) (pkt av.Packet, ok bool) {
	if d.disableAudio || d.noAudio || f.Media != mediaG711A || len(f.Data) == 0 {
		return
	}
	if d.audio == nil {
		d.audio = codec.NewPCMAlawCodecData()
	}
	if !d.started {
		return
	}
	if !d.audioOn {
		// Start the audio clock at the video clock.
		d.audioOn = true
		d.audioTime = d.videoTime
	}
	pkt = av.Packet{
		Idx:      audioIdx,
		Time:     d.audioTime,
		Duration: time.Duration(len(f.Data)) * time.Second / g711SampleRate,
		Data:     f.Data,
	}
	d.audioTime += pkt.Duration
	return pkt, true
}

func clone(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}
