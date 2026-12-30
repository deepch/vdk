# vdk — Video Development Kit

**English** · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

vdk (Video Development Kit) is a Go library of pure-Go building blocks for
video streaming servers: RTSP, RTMP, SRT and DVRIP clients, MP4, fMP4, MPEG-TS,
FLV and Matroska (MKV) containers, a WebRTC muxer, H.264,
H.265, AAC and Opus parsers, and a GOP-aware fan-out queue. No cgo is
needed except for the optional ffmpeg bindings.

vdk powers [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC),
[RTSPtoWeb](https://github.com/deepch/RTSPtoWeb),
[RTSPtoWSMP4f](https://github.com/deepch/RTSPtoWSMP4f) and the other
[projects built on it](#projects-built-on-vdk).

```bash
go get github.com/deepch/vdk@v0.0.36
```

Go 1.26.0 or newer.

## Local check

From the repository root, decode an AAC configuration and run the local examples' tests. Expect AAC LC, 48 kHz, stereo. No camera or media file is required.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

If `rtsp-info` cannot connect, check the listener and path first. Use `-n 250` to set the packet count, `-timeout 10s` for reads and `-udp` to request RTP over UDP. The Go library starts no server on installation. For a Docker deployment, see [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb).

## Contents

- [How it fits together](#how-it-fits-together)
- [Examples](#examples)
- [Packages](#packages)
- [Projects built on vdk](#projects-built-on-vdk)
- [Architecture in depth](docs/architecture.md)

## How it fits together

Everything is built around three types from package `av`: `CodecData`
describes a track, `Packet` carries one compressed frame, and
`Demuxer`/`Muxer` read and write packets. Any demuxer can feed any muxer.

```mermaid
flowchart TB
    subgraph in["Demuxers (sources)"]
        direction LR
        rtsp["format/rtsp<br/>RTSP client"]
        rtmp["format/rtmp"]
        mp4r["format/mp4"]
        tsr["format/ts"]
        flvr["format/flv"]
        mkvr["format/mkv"]
        dvrip["format/dvrip<br/>DVRIP cameras"]
        whip["format/whip<br/>WHIP ingest (OBS)"]
        srt["format/srt<br/>MPEG-TS over SRT"]
        rtsp ~~~ rtmp ~~~ mp4r ~~~ tsr ~~~ flvr ~~~ mkvr ~~~ dvrip ~~~ whip ~~~ srt
    end

    pkt(("av.Packet<br/>+ []av.CodecData"))

    subgraph mid["In between (optional)"]
        direction LR
        relay["av/relay<br/>camera sessions, reconnects"]
        pubsub["av/pubsub<br/>fan-out, GOP cache"]
        pktque["av/pktque<br/>filters, timeline"]
        transcode["av/transcode<br/>(cgo/ffmpeg)"]
        relay ~~~ pubsub ~~~ pktque ~~~ transcode
    end

    subgraph out["Muxers (sinks)"]
        direction LR
        webrtc["format/webrtcv4<br/>browser"]
        mp4w["format/mp4<br/>file"]
        fmp4["format/fmp4<br/>MSE"]
        hlsw["format/hls<br/>HLS, LL-HLS"]
        tsw["format/ts<br/>HLS segments"]
        rtmpw["format/rtmp<br/>publish"]
        mkvw["format/mkv<br/>file or live"]
        whepw["format/whep<br/>WHEP playback"]
        webrtc ~~~ mp4w ~~~ fmp4 ~~~ hlsw ~~~ tsw ~~~ rtmpw ~~~ mkvw ~~~ whepw
    end

    in --> pkt --> mid --> out
```

## Examples

The programs in [`example/`](example) use local sources. The RTSP example expects a server publishing `/cam` at 127.0.0.1:8554. Run file writers in an empty directory or select unused output paths.

| Example | What it shows |
|---|---|
| [`rtsp-info`](example/rtsp-info/main.go) | dial, read tracks, measure frame rate, GOP and bitrate |
| [`rtsp-to-mp4`](example/rtsp-to-mp4/main.go) | record to a file, start at a key frame, map track indexes |
| [`rtsp-to-webrtc`](example/rtsp-to-webrtc/main.go) | one camera to many browsers: RTSP → `pubsub` → `webrtcv4` |

```bash
go run ./example/rtsp-info rtsp://127.0.0.1:8554/cam
#   ready in 600µs
#   track 0: H264 1280x720
#   track 0: 250 packets, 25.0/s, 2657 kbit/s, 5 key frames (GOP ~50)
```

### Read an RTSP camera

```go
c, err := rtsp.DialTimeout("rtsp://127.0.0.1:8554/cam", 5*time.Second)
if err != nil {
	return err
}
defer c.Close()
c.RtspTimeout = 10 * time.Second

streams, err := c.Streams() // OPTIONS, DESCRIBE, SETUP, PLAY; waits for SPS/PPS
if err != nil {
	return err
}
for {
	pkt, err := c.ReadPacket() // one whole frame: H.264/H.265 access unit in AVCC
	if err != nil {
		return err
	}
	fmt.Println(streams[pkt.Idx].Type(), pkt.Time, pkt.IsKeyFrame, len(pkt.Data))
}
```

The client asks for RTP over the RTSP connection and switches to RTP over
UDP by itself when the server answers `461 Unsupported Transport`. For
`rtsps://`, `DialTLSTimeout` takes a `*tls.Config` (set
`RootCAs` to trust a private certificate authority).

### Copy anything to anything

```go
format.RegisterAll() // mp4, ts, flv, rtmp, rtsp, aac, mkv, webm, dvrip, srt handlers

src, _ := avutil.Open("rtsp://127.0.0.1:8554/cam")
dst, _ := avutil.Create("out.ts")
avutil.CopyFile(dst, src) // WriteHeader, packets until EOF, WriteTrailer
```

### Record to Matroska

```go
f, err := os.Create("cam.mkv")
if err != nil {
	return err
}
defer f.Close()

m := mkv.NewMuxer(f) // *os.File is seekable: Cues, SeekHead and duration
if err = m.WriteHeader(streams); err != nil {
	return err
}
for {
	pkt, err := camera.ReadPacket()
	if err != nil {
		break
	}
	if err = m.WritePacket(pkt); err != nil {
		break
	}
}
return m.WriteTrailer()
```

Given a writer that cannot seek (a pipe, an `http.ResponseWriter`),
`mkv.NewMuxer` writes a live stream instead: clusters of unknown size,
every packet flushed as it is written; `m.Live()` reports which mode it
chose. `mkv.NewDemuxer(r)` reads `.mkv` and `.webm` back and returns
errors, never panics, on a damaged file. A DVRIP camera records the same
way in one call:

```go
c, err := dvrip.DialTimeout("dvrip://127.0.0.1:34567/Main", 5*time.Second)
if err != nil {
	return err
}
defer c.Close()
f, _ := os.Create("cam.mkv")
defer f.Close()
err = c.Record(ctx, f) // starts at a key frame; until ctx is done or the stream ends
```

### Serve one camera to many browsers

```go
queue := pubsub.NewQueue()
queue.SetMaxGopCount(1)  // keep the newest GOP for instant start
queue.WriteHeader(codecs)
go func() { // the only reader of the camera
	for {
		pkt, err := camera.ReadPacket()
		if err != nil {
			return
		}
		queue.WritePacket(pkt)
	}
}()

// for each browser offer:
m := webrtcv4.NewMuxer(webrtcv4.Options{})
answer, err := m.Answer(ctx, codecs, offerSDP)
// send the answer to the browser, then:
<-m.Connected()
cursor := queue.Oldest() // starts at the cached key frame
for {
	pkt, err := cursor.ReadPacket()
	if err != nil || m.WritePacket(pkt) != nil {
		break
	}
}
```

The complete program with its HTML page is
[`example/rtsp-to-webrtc`](example/rtsp-to-webrtc/main.go).

## Packages

These status labels describe the packages on `master`. Compare the [v0.0.36 source](https://github.com/deepch/vdk/tree/v0.0.36) before relying on a newer API.

```
vdk
├── av/             core types: CodecData, Packet, Demuxer, Muxer
│   ├── avutil/     open/create by URL or extension, CopyFile, CopyPackets
│   ├── relay/      named streams: one camera session, many viewers, reconnects
│   ├── pubsub/     one writer, many readers; GOP-aligned buffer
│   ├── pktque/     packet filters: wait key frame, fix time, A/V sync
│   ├── transcode/  audio transcoding pipeline (needs cgo/ffmpeg)
│   └── avconv/     ffmpeg-like command line helper
├── codec/          codec data and bitstream parsers
│   ├── h264parser/ SPS/PPS, AVCC/Annex B, NAL units
│   ├── h265parser/ VPS/SPS/PPS, HVCC, NAL units
│   ├── aacparser/  AudioSpecificConfig, ADTS
│   ├── opusparser/ TOC, packet duration
│   └── mjpeg/
├── format/         containers and protocols
│   ├── rtsp/       RTSP client (TCP, UDP, RTSPS, MPEG-TS over RTP)
│   ├── webrtcv4/   WebRTC muxer on pion/webrtc v4
│   ├── whip/       WHIP ingest server: OBS or a browser publishes, av.Packet out
│   ├── whep/       WHEP server: WebRTC playback over plain HTTP
│   ├── srt/        SRT client and listener: MPEG-TS over SRT, av.Packet out
│   ├── mp4/ fmp4/  MP4 files; fragmented MP4 for MSE and LL-HLS
│   ├── hls/        live HLS and LL-HLS server: fMP4 segments, parts, blocking reload
│   ├── ts/         MPEG-TS mux and demux (push or pull)
│   ├── flv/ rtmp/  FLV, RTMP client and server
│   ├── mkv/        Matroska muxer and demuxer (.mkv; .webm read only)
│   ├── dvrip/      DVRIP (Xiongmai) camera client, Record to Matroska
│   ├── aac/        raw ADTS
│   └── ...         legacy and special-purpose, see below
├── cgo/ffmpeg/     optional ffmpeg decoders and encoders (cgo)
└── utils/bits/     bit readers, big-endian helpers
```

| Package | Status | Use it for |
|---|---|---|
| `av`, `av/avutil` | stable | the interfaces every package implements |
| `av/relay` | stable | a camera server's stream table: on-demand or always-on sessions, reconnects, instant first frame |
| `av/pubsub` | stable | fan-out of one live source to many consumers |
| `av/pktque` | stable | key-frame gating, timestamp fixing, A/V sync filters |
| `codec/h264parser`, `h265parser`, `aacparser`, `opusparser` | stable | building `CodecData`, splitting NAL units |
| `format/rtsp` | **recommended RTSP client** | whole access units, H.264/H.265/AAC/G.711/Opus/MPEG-TS, TCP, UDP, RTSPS |
| `format/webrtcv4` | **recommended WebRTC muxer** | browsers, pion/webrtc v4, H.264/H.265/Opus/G.711 |
| `format/whip` | new | WHIP ingest (RFC 9725) as an `http.Handler`: OBS, browsers or gstreamer publish H.264 with Opus/G.711; each session is an `av.Demuxer` |
| `format/whep` | new | WHEP playback as an `http.Handler`: POST an SDP offer, 201 with the answer and a `Location`, DELETE to hang up; H.264, G.711, Opus; Bearer token |
| `format/srt` | new | MPEG-TS over SRT (caller or listener, passphrase, stream id) on [datarhei/gosrt](https://github.com/datarhei/gosrt): H.264, H.265, AAC; rtspv2-style `Dial`/`DialContext`, packet queue and signals, `relay.DialSRT` for `av/relay`, or `avutil.Open("srt://...")` |
| `format/mp4` | stable | MP4 files (H.264, AAC, G.711 A-law/µ-law as `alaw`/`ulaw`) |
| `format/fmp4` | stable | fragmented MP4 (H.264, H.265, AAC, Opus, G.711): MSE players, HLS, LL-HLS parts; browsers do not play G.711, so `format/hls` leaves it out |
| `format/hls` | stable | live HLS / LL-HLS from any packet source, as an `http.Handler` |
| `format/ts` | stable | MPEG-TS files, TS demuxing (H.264, H.265, AAC) |
| `format/flv`, `format/rtmp` | stable | RTMP ingest and publish; `rtmps://`; H.264, H.265 as Enhanced RTMP (`hvc1`, as YouTube and ffmpeg expect), AAC, G.711 A-law/µ-law |
| `format/mkv` | stable | Matroska read and write: H.264, H.265, AAC, G.711 A-law/µ-law, PCM, Opus; files with Cues and duration, or a live stream to any `io.Writer`; `.webm` read only |
| `format/dvrip` | stable | DVRIP (Xiongmai) cameras: `dvrip://` URLs, H.264/H.265 and G.711 A-law, `Client.Record` to Matroska |
| `format/aac` | stable | raw ADTS AAC |
| `format/rtspv2` | legacy | channel-based RTSP client with replay and proxy modes. Use `client.CodecDataSnapshot()` at startup and after `SignalCodecUpdate`. Direct reads of `client.CodecData` can race with later updates. Treat codec values and their byte slices as read-only. |
| `format/webrtcv3` | legacy | pion v3 muxer; depends on `pion/dtls/v2`, which has unfixed advisories. Move to `webrtcv4` |
| `format/webrtc` | legacy | first WebRTC muxer |
| `format/mp4f`, `format/mp4m`, `format/mse`, `format/nvr`, `format/raw` | special-purpose | fMP4 writers used by RTSPtoWeb, MSE over HTTP, NVR storage, raw dumps; `mp4f` writes G.711 only after `SetG711(true)` |
| `cgo/ffmpeg`, `av/transcode` | optional | in-process H.264 decoding to `image.YCbCr`, audio decoding, encoding and resampling (FFmpeg 4.0 or newer, libswresample); needs cgo and the FFmpeg development packages, see below |

### The optional FFmpeg bindings

`cgo/ffmpeg` is the only package that uses cgo. Nothing else in vdk
imports it, so `go get github.com/deepch/vdk` and building any other
package never need FFmpeg. A program that imports `cgo/ffmpeg` needs a C
compiler, pkg-config and the FFmpeg development packages (FFmpeg 4.0 or
newer; CI tests 4.4, 5.1, 6.1, 7.1 and 9.1):

```sh
# Debian, Ubuntu
sudo apt install gcc pkg-config libavcodec-dev libavutil-dev libswresample-dev
# macOS
brew install pkg-config ffmpeg
# Alpine
apk add gcc musl-dev pkgconf ffmpeg-dev
```

Without them the build stops with `libavcodec/avcodec.h: No such file or
directory` or `Package libavcodec was not found in the pkg-config search
path`. See [cgo/ffmpeg](cgo/ffmpeg) for details.

## Projects built on vdk

These projects show how to build a streaming server with vdk.

| Project | What it does |
|---|---|
| **Into the browser** | |
| [RTSPtoWeb](https://github.com/deepch/RTSPtoWeb) | RTSP cameras onto a web page: WebRTC, MSE, HLS, LL-HLS, with a web UI and API |
| [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) | RTSP into the browser over WebRTC |
| [RTSPtoWHEP](https://github.com/deepch/RTSPtoWHEP) | RTSP cameras as WHEP endpoints, for browsers and any WHEP player |
| [RTSPtoWSMP4f](https://github.com/deepch/RTSPtoWSMP4f) | fMP4 over WebSocket, played with MSE |
| [DVRIPtoWebRTC](https://github.com/deepch/DVRIPtoWebRTC) | DVRIP (Xiongmai) cameras into the browser over WebRTC |
| [RTMPtoWebRTC](https://github.com/deepch/RTMPtoWebRTC) | RTMP into the browser over WebRTC |
| **HLS** | |
| [RTSPtoHLS](https://github.com/deepch/RTSPtoHLS) | HLS from an RTSP camera |
| [RTSPtoHLSLL](https://github.com/deepch/RTSPtoHLSLL) | low-latency HLS on MP4 segments |
| **Images and restreaming** | |
| [RTSPtoImage](https://github.com/deepch/RTSPtoImage) | a JPEG poster or an MJPEG stream from a camera |
| [RTSPtoRTMP](https://github.com/deepch/RTSPtoRTMP) | a camera, out to YouTube or Twitch over RTMP |

## Documentation

[docs/architecture.md](docs/architecture.md) covers the core types, the
time model, the RTSP client internals (RTP depacketizing, the TCP/UDP
switch, MPEG-TS), the GOP queue, the WebRTC muxer and the concurrency
rules, with diagrams. API reference: [pkg.go.dev](https://pkg.go.dev/github.com/deepch/vdk).

## License

MIT, see [LICENSE](LICENSE).

## Acknowledgements

vdk stands on the work of others. Thank you to:

- [JOY4](https://github.com/nareix/joy4) by nareix: vdk began as its
  fork. The `av` model, the codec parsers and the MP4, MPEG-TS, FLV, RTMP
  and RTSP packages grew from it.
- [mp4ff](https://github.com/Eyevinn/mp4ff) by Eyevinn Technology: the
  reference for fragmented MP4 and CMAF behind `format/fmp4`.
- [FFmpeg](https://ffmpeg.org): the AAC configuration tables in
  `codec/aacparser` follow libavcodec, and `cgo/ffmpeg` binds its codecs.
- [Pion](https://github.com/pion): `webrtc`, `rtp`, `rtcp` and
  `interceptor` carry everything WebRTC in vdk.
- [gobwas/ws](https://github.com/gobwas/ws),
  [google/uuid](https://github.com/google/uuid) and
  [gopsutil](https://github.com/shirou/gopsutil), used by `format/mse`,
  `format/rtspv2` and `format/nvr`.
- Everyone who sent a fix or a feature:
  [contributors](https://github.com/deepch/vdk/graphs/contributors).
