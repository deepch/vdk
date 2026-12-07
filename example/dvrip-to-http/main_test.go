package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/example/internal/testmedia"
	"github.com/deepch/vdk/format/mkv"
)

func TestServe(t *testing.T) {
	web := httptest.NewServer(handler(testmedia.DVRIPDevice(t)))
	defer web.Close()
	res, err := http.Get(web.URL + "/live.mkv")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "video/x-matroska" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	d := mkv.NewDemuxer(res.Body)
	codecs, err := d.Streams()
	if err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 2 || codecs[0].Type() != av.H264 || codecs[1].Type() != av.PCM_ALAW {
		t.Fatalf("codecs %v", codecs)
	}
	for i := 0; i < 40; i++ {
		pkt, err := d.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && !pkt.IsKeyFrame {
			t.Fatal("does not start at a key frame")
		}
	}
}
