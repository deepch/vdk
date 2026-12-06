package dvrip

import (
	"strings"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
)

var CodecTypes = []av.CodecType{av.H264, av.H265, av.PCM_ALAW}

// Handler registers dvrip:// URLs with avutil.
func Handler(h *avutil.RegisterHandler) {
	h.UrlDemuxer = func(uri string) (ok bool, demuxer av.DemuxCloser, err error) {
		if !strings.HasPrefix(uri, "dvrip://") {
			return
		}
		ok = true
		demuxer, err = Dial(uri)
		return
	}
	h.CodecTypes = CodecTypes
}
