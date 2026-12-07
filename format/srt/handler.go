package srt

import (
	"strings"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
)

// Handler registers srt:// URLs with avutil.Open: the URL is dialed with
// the default timeouts and read as an av.DemuxCloser.
func Handler(h *avutil.RegisterHandler) {
	h.UrlDemuxer = func(uri string) (ok bool, demuxer av.DemuxCloser, err error) {
		if !strings.HasPrefix(uri, "srt://") {
			return
		}
		ok = true
		client, err := Dial(SRTClientOptions{URL: uri})
		if err != nil {
			return
		}
		demuxer = demuxCloser{client}
		return
	}
}

// demuxCloser adapts Close to av.DemuxCloser.
type demuxCloser struct {
	*SRTClient
}

func (d demuxCloser) Close() error {
	d.SRTClient.Close()
	return nil
}
