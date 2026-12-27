package sdp

import (
	"testing"

	"github.com/deepch/vdk/av"
)

func TestParse(t *testing.T) {
	_, medias := Parse(`
v=0
o=- 1459325504777324 1 IN IP4 192.168.0.123
s=RTSP/RTP stream from Network Video Server
i=mpeg4cif
t=0 0
a=tool:LIVE555 Streaming Media v2009.09.28
a=type:broadcast
a=control:*
a=range:npt=0-
a=x-qt-text-nam:RTSP/RTP stream from Network Video Server
a=x-qt-text-inf:mpeg4cif
m=video 0 RTP/AVP 96
c=IN IP4 0.0.0.0
b=AS:300
a=rtpmap:96 H264/90000
a=fmtp:96 profile-level-id=420029; packetization-mode=1; sprop-parameter-sets=Z00AHpWoKA9k,aO48gA==
a=x-dimensions: 720, 480
a=x-framerate: 15
a=control:track1
m=audio 0 RTP/AVP 96
c=IN IP4 0.0.0.0
b=AS:256
a=rtpmap:96 MPEG4-GENERIC/16000/2
a=fmtp:96 streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408
a=control:track2
m=audio 0 RTP/AVP 0
c=IN IP4 0.0.0.0
b=AS:50
a=recvonly
a=control:rtsp://109.195.127.207:554/mpeg4cif/trackID=2
a=rtpmap:0 PCMU/8000
a=Media_header:MEDIAINFO=494D4B48010100000400010010710110401F000000FA000000000000000000000000000000000000;
a=appversion:1.0
`)
	want := []av.CodecType{av.H264, av.AAC, av.PCM_MULAW}
	if len(medias) != len(want) {
		t.Fatalf("got %d medias, want %d", len(medias), len(want))
	}
	for i, m := range medias {
		if m.Type != want[i] {
			t.Errorf("media %d: type %v, want %v", i, m.Type, want[i])
		}
	}
	if len(medias[0].SpropParameterSets) != 2 || medias[1].TimeScale != 16000 {
		t.Errorf("fmtp not parsed: %+v %+v", medias[0], medias[1])
	}
}

// A media line without a port must not panic (#135).
func TestParseShortMediaLine(t *testing.T) {
	for _, line := range []string{"m=video", "m=audio", "m="} {
		Parse("v=0\r\n" + line + "\r\na=rtpmap:96 H264/90000\r\n")
	}
}

func TestSessionControl(t *testing.T) {
	for _, section := range []string{"m=application 0 RTP/AVP 96", "m=invalid", "m=audio 0 RTP/AVP bad"} {
		sess, media, control := ParseWithControl("u=info\na=control: all \n" + section + "\na=control:ignored\nm=audio 0 RTP/AVP 8\na=control:track")
		if sess.Uri != "info" || control != "all" || len(media) != 1 || media[0].Control != "track" {
			t.Errorf("%s: %+v %q %+v", section, sess, control, media)
		}
	}
}
