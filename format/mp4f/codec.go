package mp4f

import (
	"bytes"
	"errors"

	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// ErrNoParameterSets is returned by InitSegment for an H.264 track without
// SPS and PPS, or an H.265 track without VPS, SPS and PPS. The RTSP client
// (format/rtspv2) hands out such codec data while it waits for the
// parameter sets in the stream when the SDP has none (WaitCodec); the init
// segment can be made after its SignalCodecUpdate.
var ErrNoParameterSets = errors.New("mp4f: no parameter sets yet, wait for the codec update")

// h264Codec returns cd with what the avc1 sample entry and the codec
// string need: the SPS and PPS (parsed from Record when only that is set)
// and a decoder configuration record whose profile, compatibility and level
// bytes are those of the SPS.
func h264Codec(cd h264parser.CodecData) (h264parser.CodecData, error) {
	if len(cd.RecordInfo.SPS) == 0 && len(cd.Record) > 0 {
		if c, err := h264parser.NewCodecDataFromAVCDecoderConfRecord(cd.Record); err == nil {
			cd = c
		}
	}
	if len(cd.RecordInfo.SPS) == 0 || len(cd.RecordInfo.SPS[0]) < 4 || len(cd.RecordInfo.PPS) == 0 {
		return cd, ErrNoParameterSets
	}
	sps := cd.RecordInfo.SPS[0]
	r := &cd.RecordInfo
	if len(cd.Record) < 4 || r.AVCProfileIndication != sps[1] || r.ProfileCompatibility != sps[2] || r.AVCLevelIndication != sps[3] ||
		cd.Record[1] != sps[1] || cd.Record[2] != sps[2] || cd.Record[3] != sps[3] {
		r.AVCProfileIndication, r.ProfileCompatibility, r.AVCLevelIndication = sps[1], sps[2], sps[3]
		if len(cd.Record) == 0 {
			r.LengthSizeMinusOne = 3 // packets carry 4-byte NAL unit lengths
		}
		cd.Record = make([]byte, r.Len())
		r.Marshal(cd.Record)
	}
	if cd.SPSInfo.Width == 0 {
		cd.SPSInfo, _ = h264parser.ParseSPS(sps)
	}
	return cd, nil
}

// h265Codec returns cd with a decoder configuration record for an hvc1
// sample entry: VPS, SPS and PPS all in the record, each array marked
// complete. hvc1 rather than hev1 because Apple's decoders (Safari's Media
// Source Extensions among them) only take hvc1.
func h265Codec(cd h265parser.CodecData) (h265parser.CodecData, error) {
	if len(cd.RecordInfo.SPS) == 0 && len(cd.Record) > 0 {
		if c, err := h265parser.NewCodecDataFromAVCDecoderConfRecord(cd.Record); err == nil {
			cd = c
		}
	}
	ri := cd.RecordInfo
	if len(ri.VPS) == 0 || len(ri.SPS) == 0 || len(ri.PPS) == 0 {
		return cd, ErrNoParameterSets
	}
	if !hvccComplete(cd.Record) {
		c, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(ri.VPS[0], ri.SPS[0], ri.PPS[0])
		if err != nil {
			return cd, err
		}
		cd = c
	}
	return cd, nil
}

// hvccComplete reports whether an HEVCDecoderConfigurationRecord has a
// profile and, for every parameter set array, array_completeness set.
func hvccComplete(rec []byte) bool {
	if len(rec) < 23 || rec[1]&0x1f == 0 {
		return false
	}
	n := 23
	for i := 0; i < int(rec[22]); i++ {
		if len(rec) < n+3 {
			return false
		}
		typ := rec[n] & 0x3f
		if typ >= h265parser.NAL_UNIT_VPS && typ <= h265parser.NAL_UNIT_PPS && rec[n]&0x80 == 0 {
			return false
		}
		count := int(rec[n+1])<<8 | int(rec[n+2])
		n += 3
		for j := 0; j < count; j++ {
			if len(rec) < n+2 {
				return false
			}
			n += 2 + (int(rec[n])<<8 | int(rec[n+1]))
		}
	}
	return n <= len(rec)
}

// stripParameterSets drops from an AVCC H.265 sample the VPS, SPS and PPS
// NAL units that are the same as those in the hvc1 sample entry: with
// array_completeness set they must not repeat in the samples. Parameter
// sets that differ are kept.
func stripParameterSets(data []byte, cd h265parser.CodecData) []byte {
	var out []byte
	for n := 0; n+4 <= len(data); {
		size := int(data[n])<<24 | int(data[n+1])<<16 | int(data[n+2])<<8 | int(data[n+3])
		if size < 2 || n+4+size > len(data) {
			if out == nil {
				return data
			}
			return append(out, data[n:]...)
		}
		nalu := data[n+4 : n+4+size]
		var sets [][]byte
		switch (nalu[0] >> 1) & 0x3f {
		case h265parser.NAL_UNIT_VPS:
			sets = cd.RecordInfo.VPS
		case h265parser.NAL_UNIT_SPS:
			sets = cd.RecordInfo.SPS
		case h265parser.NAL_UNIT_PPS:
			sets = cd.RecordInfo.PPS
		}
		same := false
		for _, s := range sets {
			same = same || bytes.Equal(s, nalu)
		}
		if same && out == nil {
			out = append(make([]byte, 0, len(data)), data[:n]...)
		} else if !same && out != nil {
			out = append(out, data[n:n+4+size]...)
		}
		n += 4 + size
	}
	if out == nil {
		return data
	}
	return out
}
