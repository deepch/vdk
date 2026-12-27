package rtspv2

import (
	"encoding/binary"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"time"
)

const (
	TimeBaseFactor = 90
	TimeDelay      = 1
)

func (client *RTSPClient) RTPDemuxer(payloadRAW *[]byte) ([]*av.Packet, bool) {
	content := *payloadRAW
	if len(content) < 4+RTPHeaderSize {
		return nil, false
	}
	firstByte := content[4]
	padding := (firstByte>>5)&1 == 1
	extension := (firstByte>>4)&1 == 1
	CSRCCnt := int(firstByte & 0x0f)
	client.sequenceNumber = int(binary.BigEndian.Uint16(content[6:8]))
	client.timestamp = int64(binary.BigEndian.Uint32(content[8:16]))

	if isRTCPPacket(content) {
		client.Println("skipping RTCP packet")
		return nil, false
	}

	client.offset = RTPHeaderSize

	client.end = len(content)
	if client.end-client.offset >= 4*CSRCCnt {
		client.offset += 4 * CSRCCnt
	}
	if extension && len(content) < 4+client.offset+2+2 {
		return nil, false
	}
	if extension && client.end-client.offset >= 4 {
		extLen := 4 * int(binary.BigEndian.Uint16(content[4+client.offset+2:]))
		client.offset += 4
		if client.end-client.offset >= extLen {
			client.offset += extLen
		}
	}
	if padding && client.end-client.offset > 0 {
		paddingLen := int(content[client.end-1])
		if client.end-client.offset >= paddingLen {
			client.end -= paddingLen
		}
	}
	client.offset += 4
	if len(content) < client.end || client.offset >= client.end {
		return nil, false
	}

	ssrc := 1<<32 | uint64(binary.BigEndian.Uint32(content[12:16]))
	switch int(content[1]) {
	case client.videoID:
		if client.videoCodec == av.H264 && !client.acceptH264Fragment(uint32(ssrc), content[client.offset:client.end]) {
			return nil, false
		}
		client.videoSSRC.Store(ssrc)
		return client.handleVideo(content, ssrc)
	case client.audioID:
		client.audioSSRC.Store(ssrc)
		return client.handleAudio(content)
	}
	return nil, false
}

// A FU-A continuation belongs to the source that started the NAL. Reject
// foreign fragments before updating the feedback SSRC or video clock.
func (client *RTSPClient) acceptH264Fragment(ssrc uint32, nal []byte) bool {
	if nal[0]&0x1f != 28 {
		client.fuStarted = false
		return true
	}
	if len(nal) < 3 {
		return false
	}
	seq := uint16(client.sequenceNumber)
	if nal[1]&0x80 != 0 {
		client.fuSSRC = ssrc
		client.fuTimestamp = client.timestamp
	} else {
		if !client.fuStarted || ssrc != client.fuSSRC {
			return false
		}
		if seq != client.fuNextSeq || client.timestamp != client.fuTimestamp {
			client.fuStarted = false
			client.BufferRtpPacket.Reset()
			return false
		}
	}
	client.fuNextSeq = seq + 1
	return true
}

// A delayed burst and a sender restarting both counters can look identical.
// Track the earlier series separately so either can advance without losing
// the last timestamp and final packet number of the original series.
type earlierVideoClock struct {
	valid    bool
	ts       uint32
	end      uint16
	advanced bool
}

// Compare complete payloads, from the previous end to the next start.
// Signed differences handle wrap within half the RTP counter range.
func (client *RTSPClient) videoDuration(ssrc uint64, start uint16) time.Duration {
	ts, end := uint32(client.timestamp), uint16(client.sequenceNumber)
	delta := int32(ts - uint32(client.PreVideoTS))
	early := &client.earlierVideo
	originalGap := int16(start - client.previousVideoSeq)
	gap := int16(start - early.end)
	step := int32(ts - early.ts)
	switch {
	case client.previousVideoSSRC != ssrc:
		// Allow a continuous clock across SSRC changes up to one second
		// (1 fps). Independent sources otherwise start with zero duration.
		if client.previousVideoSSRC == 0 || delta < 0 || delta > 1000*TimeBaseFactor {
			delta = 0
		}
	case delta == 0 && end == client.previousVideoSeq,
		early.valid && ts == early.ts && end == early.end:
		// Match a retransmission by its final packet before comparing
		// FU starts. Neither clock should advance or be discarded.
		return 0
	case delta < 0:
		// When sequence numbers also went backwards, only adjacent
		// payloads establish continuity. Across a hole these could be
		// unrelated late frames, so start again with zero duration.
		// A continuing sequence after the original frame permits loss.
		continuing := int16(early.end-client.previousVideoSeq) > 0 && originalGap > 0
		if !early.valid || gap <= 0 || step < 0 || (gap != 1 && !continuing) {
			*early = earlierVideoClock{valid: true, ts: ts, end: end}
			return 0
		}
		early.ts, early.end = ts, end
		early.advanced = early.advanced || step > 0
		return time.Duration(step/TimeBaseFactor) * time.Millisecond
	case early.advanced && gap > 0 && step > 0:
		// At crossover use the closest preceding sequence, keeping the
		// original on ties. A rate change and packet loss can both grow
		// the interval, so duration alone cannot disprove a restart.
		// A reordered burst with renumbered packets can look identical.
		if originalGap < 0 || gap < originalGap {
			delta = step
		}
	}
	*early = earlierVideoClock{}
	client.previousVideoSSRC = ssrc
	client.previousVideoSeq = end
	client.PreVideoTS = client.timestamp
	return time.Duration(delta/TimeBaseFactor) * time.Millisecond
}

func (client *RTSPClient) handleVideo(content []byte, ssrc uint64) ([]*av.Packet, bool) {
	// Keep the initial RTP timestamp visible even before the first FU completes.
	if client.previousVideoSSRC == 0 {
		client.PreVideoTS = client.timestamp
	}
	if client.PreSequenceNumber != 0 && client.sequenceNumber-client.PreSequenceNumber != 1 {
		client.Println("drop packet", client.sequenceNumber-1)
	}
	client.PreSequenceNumber = client.sequenceNumber
	if client.BufferRtpPacket.Len() > 4048576 {
		client.Println("Big Buffer Flush")
		if client.videoCodec == av.H264 {
			client.fuStarted = false
		}
		client.BufferRtpPacket.Truncate(0)
		client.BufferRtpPacket.Reset()
	}
	// An RTP payload is one NAL unit, an aggregation or a fragment
	// (RFC 6184, RFC 7798); it is not Annex B or AVCC, so it must not go
	// through SplitNALUs (#116).
	nal := content[client.offset:client.end]
	var retmap []*av.Packet
	if client.videoCodec == av.H265 {
		retmap = client.handleH265Payload(nal, retmap)
	} else if client.videoCodec == av.H264 {
		retmap = client.handleH264Payload(content, nal, retmap)
	}
	if len(retmap) > 0 {
		start := uint16(client.sequenceNumber)
		if (client.videoCodec == av.H264 && nal[0]&31 == 28) ||
			(client.videoCodec == av.H265 && (nal[0]>>1)&63 == 49) {
			start = client.fuStartSeq
		}
		duration := client.videoDuration(ssrc, start)
		for _, packet := range retmap {
			packet.Duration = duration
		}
		return retmap, true
	}

	return nil, false
}

func (client *RTSPClient) handleH264Payload(content, nal []byte, retmap []*av.Packet) []*av.Packet {
	if len(nal) == 0 {
		return retmap
	}
	naluType := nal[0] & 0x1f
	switch {
	case naluType >= 1 && naluType <= 5:
		retmap = client.appendVideoPacket(retmap, nal, naluType == 5)
	case naluType == h264parser.NALU_SPS:
		client.CodecUpdateSPS(nal)
	case naluType == h264parser.NALU_PPS:
		client.CodecUpdatePPS(nal)
	case naluType == 24:
		packet := nal[1:]
		for len(packet) >= 2 {
			size := int(packet[0])<<8 | int(packet[1])
			if size == 0 || size+2 > len(packet) {
				break // malformed aggregation (#114)
			}
			naluTypefs := packet[2] & 0x1f
			switch {
			case naluTypefs >= 1 && naluTypefs <= 5:
				retmap = client.appendVideoPacket(retmap, packet[2:size+2], naluTypefs == 5)
			case naluTypefs == h264parser.NALU_SPS:
				client.CodecUpdateSPS(packet[2 : size+2])
			case naluTypefs == h264parser.NALU_PPS:
				client.CodecUpdatePPS(packet[2 : size+2])
			}
			packet = packet[size+2:]
		}
	case naluType == 28:
		if len(nal) < 3 {
			break
		}
		fuIndicator := content[client.offset]
		fuHeader := content[client.offset+1]
		isStart := fuHeader&0x80 != 0
		isEnd := fuHeader&0x40 != 0
		if isStart {
			client.fuStartSeq = uint16(client.sequenceNumber)
			client.fuStarted = true
			client.BufferRtpPacket.Truncate(0)
			client.BufferRtpPacket.Reset()
			client.BufferRtpPacket.Write([]byte{fuIndicator&0xe0 | fuHeader&0x1f})
		}
		if client.fuStarted {
			client.BufferRtpPacket.Write(content[client.offset+2 : client.end])
			if isEnd {
				client.fuStarted = false
				naluTypef := client.BufferRtpPacket.Bytes()[0] & 0x1f
				if naluTypef == 7 || naluTypef == 9 {
					bufered, _ := h264parser.SplitNALUs(append([]byte{0, 0, 0, 1}, client.BufferRtpPacket.Bytes()...))
					for _, v := range bufered {
						naluTypefs := v[0] & 0x1f
						switch {
						case naluTypefs == 5:
							client.BufferRtpPacket.Reset()
							client.BufferRtpPacket.Write(v)
							naluTypef = 5
						case naluTypefs == h264parser.NALU_SPS:
							client.CodecUpdateSPS(v)
						case naluTypefs == h264parser.NALU_PPS:
							client.CodecUpdatePPS(v)
						}
					}
				}
				retmap = client.appendVideoPacket(retmap, client.BufferRtpPacket.Bytes(), naluTypef == 5)
			}
		}
	default:
		//client.Println("Unsupported NAL Type", naluType)
	}

	return retmap
}

// isH265Key reports IRAP pictures (BLA, IDR, CRA): a decoder can start
// at any of them (#97).
func isH265Key(naluType byte) bool {
	return naluType >= 16 && naluType <= 21
}

func (client *RTSPClient) handleH265Payload(nal []byte, retmap []*av.Packet) []*av.Packet {
	if len(nal) < 2 {
		return retmap
	}
	naluType := (nal[0] >> 1) & 0x3f
	switch {
	case naluType <= 31: // VCL: every slice type, not only TRAIL_R
		retmap = client.appendVideoPacket(retmap, nal, isH265Key(naluType))
	case naluType == h265parser.NAL_UNIT_VPS:
		client.CodecUpdateVPS(nal)
	case naluType == h265parser.NAL_UNIT_SPS:
		client.CodecUpdateSPS(nal)
	case naluType == h265parser.NAL_UNIT_PPS:
		client.CodecUpdatePPS(nal)
	case naluType == 48: // aggregation packet (#115)
		packet := nal[2:]
		for len(packet) >= 2 {
			size := int(packet[0])<<8 | int(packet[1])
			if size < 2 || size+2 > len(packet) {
				break
			}
			if unit := packet[2 : size+2]; (unit[0]>>1)&0x3f < 48 {
				retmap = client.handleH265Payload(unit, retmap)
			}
			packet = packet[size+2:]
		}
	case naluType == h265parser.NAL_UNIT_UNSPECIFIED_49: // fragmentation unit
		if len(nal) < 4 {
			break
		}
		se := nal[2] >> 6
		fuType := nal[2] & 0x3f
		switch se {
		case 2:
			client.fuStartSeq = uint16(client.sequenceNumber)
			client.fuStarted = true
			client.BufferRtpPacket.Truncate(0)
			client.BufferRtpPacket.Reset()
			client.BufferRtpPacket.Write([]byte{(nal[0] & 0x81) | (fuType << 1), nal[1]})
			client.BufferRtpPacket.Write(nal[3:])
		case 1:
			if client.fuStarted {
				client.fuStarted = false
				client.BufferRtpPacket.Write(nal[3:])
				retmap = client.handleH265Payload(client.BufferRtpPacket.Bytes(), retmap)
			}
		default:
			if client.fuStarted {
				client.BufferRtpPacket.Write(nal[3:])
			}
		}
	}
	return retmap
}

func (client *RTSPClient) handleAudio(content []byte) ([]*av.Packet, bool) {
	if client.PreAudioTS == 0 {
		client.PreAudioTS = client.timestamp
	}
	nalRaw, _ := h264parser.SplitNALUs(content[client.offset:client.end])
	var retmap []*av.Packet
	for _, nal := range nalRaw {
		var duration time.Duration
		switch client.audioCodec {
		case av.PCM_MULAW, av.PCM_ALAW:
			duration = time.Duration(len(nal)) * time.Second / time.Duration(client.AudioTimeScale)
			retmap = client.appendAudioPacket(retmap, nal, duration)
		case av.OPUS:
			duration = time.Duration(20) * time.Millisecond
			retmap = client.appendAudioPacket(retmap, nal, duration)
		case av.AAC:
			if len(nal) < 2 {
				break
			}
			auHeadersLength := uint16(0) | (uint16(nal[0]) << 8) | uint16(nal[1])
			auHeadersCount := auHeadersLength >> 4
			framesPayloadOffset := 2 + int(auHeadersCount)<<1
			if framesPayloadOffset > len(nal) {
				break
			}
			auHeaders := nal[2:framesPayloadOffset]
			framesPayload := nal[framesPayloadOffset:]
			for i := 0; i < int(auHeadersCount); i++ {
				if len(auHeaders) < 2 {
					break
				}
				auHeader := uint16(0) | (uint16(auHeaders[0]) << 8) | uint16(auHeaders[1])
				frameSize := auHeader >> 3
				if int(frameSize) > len(framesPayload) {
					break
				}
				frame := framesPayload[:frameSize]
				auHeaders = auHeaders[2:]
				framesPayload = framesPayload[frameSize:]
				if _, _, _, _, err := aacparser.ParseADTSHeader(frame); err == nil {
					frame = frame[7:]
				}
				duration = time.Duration((float32(1024)/float32(client.AudioTimeScale))*1000*1000*1000) * time.Nanosecond
				retmap = client.appendAudioPacket(retmap, frame, duration)
			}
		}
	}
	if len(retmap) > 0 {
		client.PreAudioTS = client.timestamp
		return retmap, true
	}
	return nil, false
}

func (client *RTSPClient) appendAudioPacket(retmap []*av.Packet, nal []byte, duration time.Duration) []*av.Packet {
	client.AudioTimeLine += duration
	return append(retmap, &av.Packet{
		Data:            nal,
		CompositionTime: time.Duration(1) * time.Millisecond,
		Duration:        duration,
		Idx:             client.audioIDX,
		IsKeyFrame:      false,
		Time:            client.AudioTimeLine,
	})
}

func (client *RTSPClient) appendVideoPacket(retmap []*av.Packet, nal []byte, isKeyFrame bool) []*av.Packet {
	return append(retmap, &av.Packet{
		Data:            append(binSize(len(nal)), nal...),
		CompositionTime: time.Duration(TimeDelay) * time.Millisecond,
		Idx:             client.videoIDX,
		IsKeyFrame:      isKeyFrame,
		Time:            time.Duration(client.timestamp/TimeBaseFactor) * time.Millisecond,
	})
}
