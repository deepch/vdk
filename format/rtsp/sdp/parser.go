package sdp

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"log"
	"strconv"
	"strings"

	"github.com/deepch/vdk/av"
)

type Session struct {
	Uri string
}

type Media struct {
	AVType             string
	Type               av.CodecType
	FPS                int
	TimeScale          int
	Control            string
	Rtpmap             int
	ChannelCount       int
	Config             []byte
	SpropParameterSets [][]byte
	SpropVPS           []byte
	SpropSPS           []byte
	SpropPPS           []byte
	PayloadType        int
	SizeLength         int
	IndexLength        int
	MP2T               bool // MPEG-TS payload (RFC 2250)
}

func Parse(content string) (Session, []Media) {
	sess, medias, _ := ParseWithControl(content)
	return sess, medias
}

// ParseWithControl also returns the session-level a=control, distinct from u=.
func ParseWithControl(content string) (sess Session, medias []Media, control string) {
	sess, medias, control, _ = ParseWithDurations(content)
	return
}

// ParseWithDurations also returns RFC 3640 constantDuration in RTP ticks
// per track. Zero means absent, -1 means invalid or conflicting signaling.
func ParseWithDurations(content string) (sess Session, medias []Media, control string, ticks []int64) {
	inSession := true
	var media *Media
	for _, line := range strings.Split(content, "\n") {
		kind, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch kind {
		case "u":
			sess.Uri = value
		case "m":
			inSession = false
			media = nil
			fields := strings.Fields(value)
			if len(fields) < 4 || (fields[0] != "audio" && fields[0] != "video") {
				continue
			}
			// The RTSP client accepts one payload per track, the first listed.
			pt, err := strconv.Atoi(fields[3])
			if err != nil || pt < 0 || pt > 127 {
				continue
			}
			medias = append(medias, Media{AVType: fields[0], PayloadType: pt, MP2T: pt == 33})
			ticks = append(ticks, 0)
			media = &medias[len(medias)-1]
			switch pt {
			case 0:
				media.Type = av.PCM_MULAW
			case 8:
				media.Type = av.PCM_ALAW
			}
		case "a":
			key, val, ok := strings.Cut(value, ":")
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			if inSession && key == "control" {
				control = val
			}
			if media == nil {
				continue
			}
			switch key {
			case "control":
				media.Control = val
			case "x-framerate":
				media.FPS, _ = strconv.Atoi(val)
			case "rtpmap", "fmtp":
				i := strings.IndexAny(val, " \t")
				if i < 0 {
					continue
				}
				pt, err := strconv.Atoi(val[:i])
				if err != nil || pt != media.PayloadType {
					continue
				}
				params := strings.TrimSpace(val[i:])
				if key == "rtpmap" {
					media.Rtpmap = pt
					parseRtpmap(media, params)
				} else {
					parseFmtp(media, params, &ticks[len(ticks)-1])
				}
			}
		}
	}
	return
}

func parseRtpmap(media *Media, params string) {
	keyval := strings.Split(params, "/")
	if len(keyval) < 2 {
		return
	}
	key := keyval[0]
	switch strings.ToUpper(key) {
	case "MPEG4-GENERIC":
		media.Type = av.AAC
	case "L16":
		media.Type = av.PCM
	case "OPUS":
		media.Type = av.OPUS
		if len(keyval) > 2 {
			if i, err := strconv.Atoi(keyval[2]); err == nil {
				media.ChannelCount = i
			}
		}
	case "H264":
		media.Type = av.H264
	case "JPEG":
		media.Type = av.JPEG
	case "H265":
		media.Type = av.H265
	case "HEVC":
		media.Type = av.H265
	case "PCMA":
		media.Type = av.PCM_ALAW
	case "PCMU":
		media.Type = av.PCM_MULAW
	case "MP2T":
		media.MP2T = true
	}
	if i, err := strconv.Atoi(keyval[1]); err == nil {
		media.TimeScale = i
	}
}

func parseFmtp(media *Media, params string, ticks *int64) {
	for _, param := range strings.Split(params, ";") {
		key, val, ok := strings.Cut(param, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !ok {
			switch key {
			case "constantduration", "config", "sizelength", "indexlength", "indexdeltalength":
				*ticks = -1
			}
			continue
		}
		val = strings.TrimSpace(val)
		switch key {
		case "constantduration":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil || n == 0 || (*ticks != 0 && *ticks != int64(n)) {
				*ticks = -1
			} else {
				*ticks = int64(n)
			}
		case "config":
			config, err := hex.DecodeString(val)
			if err != nil || len(config) == 0 || (media.Config != nil && !bytes.Equal(media.Config, config)) {
				*ticks = -1
			}
			media.Config = config
		case "sizelength", "indexlength", "indexdeltalength":
			// The depacketizer assumes 13/3/3 only when widths are omitted.
			// Preserve legacy parsing, but don't infer timing for ambiguous AUs.
			want := uint64(3)
			if key == "sizelength" {
				want = 13
				media.SizeLength, _ = strconv.Atoi(val)
			} else if key == "indexlength" {
				media.IndexLength, _ = strconv.Atoi(val)
			}
			if n, err := strconv.ParseUint(val, 10, 32); err != nil || n != want {
				*ticks = -1
			}
		case "sprop-vps":
			val, err := base64.StdEncoding.DecodeString(val)
			if err == nil {
				media.SpropVPS = val
			} else {
				log.Println("SDP: decode vps error", err)
			}
		case "sprop-sps":
			val, err := base64.StdEncoding.DecodeString(val)
			if err == nil {
				media.SpropSPS = val
			} else {
				log.Println("SDP: decode sps error", err)
			}
		case "sprop-pps":
			val, err := base64.StdEncoding.DecodeString(val)
			if err == nil {
				media.SpropPPS = val
			} else {
				log.Println("SDP: decode pps error", err)
			}
		case "sprop-parameter-sets":
			fields := strings.Split(val, ",")
			for _, field := range fields {
				field = strings.TrimSpace(field)
				if field == "" {
					continue
				}
				val, _ := base64.StdEncoding.DecodeString(field)
				media.SpropParameterSets = append(media.SpropParameterSets, val)
			}
		}
	}
}
