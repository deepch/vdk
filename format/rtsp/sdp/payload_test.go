package sdp

import (
	"reflect"
	"testing"

	"github.com/deepch/vdk/av"
)

func TestParseSelectedPayload(t *testing.T) {
	for _, tc := range []struct {
		name, sdp string
		want      Media
	}{
		{"single config", "m=audio 0 RTP/AVP 97\r\na=rtpmap:97 MPEG4-GENERIC/44100/2\r\na=fmtp:97 config=1210\r\n",
			Media{AVType: "audio", PayloadType: 97, Rtpmap: 97, Type: av.AAC, TimeScale: 44100, Config: []byte{0x12, 0x10}}},
		{"static zero", `m=audio 0 RTP/AVP 0 8
a=rtpmap:0 PCMU/8000
a=rtpmap:8 PCMA/8000
a=fmtp:bad config=1234;indexlength=2`,
			Media{AVType: "audio", Type: av.PCM_MULAW, TimeScale: 8000}},
		{"static without matching map", `m=audio 0 RTP/AVP 8 0
a=rtpmap:0 PCMU/8000`, Media{AVType: "audio", PayloadType: 8, Type: av.PCM_ALAW}},
		{"whitespace and reordered attributes", "m=audio  0\tRTP/AVP  97 96\na=rtpmap:96 opus/48000/2\na=fmtp: 97\t config = 1210 ; sizeLength = 13 ; indexLength=3\na=rtpmap:97   MPEG4-GENERIC/44100/2\na=fmtp:96 config=1408;sizelength=6\na=control: track1",
			Media{AVType: "audio", PayloadType: 97, Rtpmap: 97, Type: av.AAC, TimeScale: 44100, Config: []byte{0x12, 0x10}, SizeLength: 13, IndexLength: 3, Control: "track1"}},
		{"video isolation", `m=video 0 RTP/AVP 96 98
a=fmtp:96 sprop-parameter-sets=AQ==, Ag==
a=rtpmap:96 H264/90000
a=rtpmap:98 MP2T/45000
a=fmtp:98 sprop-vps=Aw==;sprop-sps=BA==;sprop-pps=BQ==
a=x-framerate: 25
m=application 0 RTP/AVP 96
a=control:ignored`, Media{AVType: "video", PayloadType: 96, Rtpmap: 96, Type: av.H264, TimeScale: 90000, FPS: 25, SpropParameterSets: [][]byte{{1}, {2}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := Parse(tc.sdp)
			if !reflect.DeepEqual(got, []Media{tc.want}) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
