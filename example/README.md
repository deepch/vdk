# Examples

Small, self-contained programs that show how to use vdk. Every example is one
`main.go` with flags instead of hardcoded addresses, stops cleanly on Ctrl+C,
and has a README with the command line and the output to expect. Run them
from the repository root:

```sh
go run ./example/file-info clip.mp4
go run ./example/rtsp-to-webrtc -listen :8080 rtsp://user:pass@192.168.1.10/stream
```

Inputs are opened with [av/avutil](../av/avutil), so wherever an example reads
"a file or a URL" it takes `.mp4`, `.ts`, `.flv`, `.mkv`, `.webm`, `.aac` and
`rtsp://`, `rtmp://`, `srt://` and `dvrip://` URLs.

## Inspect streams and codecs

| Example | What it does |
| --- | --- |
| [file-info](file-info) | Tracks, duration, frame rate, GOP and bitrate of a file or stream |
| [file-packets](file-packets) | Every packet, one line each, like `ffprobe -show_packets` |
| [rtsp-info](rtsp-info) | Tracks and first-packet statistics of an RTSP stream |
| [rtsp-sdp](rtsp-sdp) | The SDP of an RTSP server (DESCRIBE only, nothing is played) |
| [rtmp-info](rtmp-info) | Tracks, first-packet statistics and bytes of an RTMP stream |
| [dvrip-info](dvrip-info) | Tracks and first-packet statistics of a DVR-IP camera |
| [srt-info](srt-info) | Tracks and first-packet statistics of MPEG-TS over SRT, caller or listener |
| [h264-sps](h264-sps) | Decode H.264 SPS/PPS: profile, level, size, frame rate, avc1 tag |
| [h265-sps](h265-sps) | Decode H.265 VPS/SPS/PPS: profile, tier, level, size, hvc1 tag |
| [h264-nalus](h264-nalus) | NAL units and slice types of every H.264/H.265 frame |
| [aac-config](aac-config) | Decode an AAC AudioSpecificConfig or scan an ADTS file |

## RTSP cameras

| Example | What it does |
| --- | --- |
| [rtsp-to-mp4](rtsp-to-mp4) | Record RTSP into MP4 (H.264, AAC, G.711) |
| [rtsp-to-mkv](rtsp-to-mkv) | Record RTSP into Matroska, or pipe live MKV to a player |
| [rtsp-to-udp](rtsp-to-udp) | Re-send RTSP as MPEG-TS over UDP (unicast or multicast) |
| [rtsp-to-http-flv](rtsp-to-http-flv) | Serve RTSP as HTTP-FLV for flv.js/mpegts.js, VLC, OBS |
| [rtsp-to-hls](rtsp-to-hls) | Serve RTSP as live HLS / Low-Latency HLS (fMP4) |
| [rtsp-to-rtmp](rtsp-to-rtmp) | Restream RTSP to an RTMP server (YouTube, Twitch, nginx-rtmp) |
| [rtsp-to-webrtc](rtsp-to-webrtc) | Play RTSP in browsers over WebRTC |
| [rtsp-to-mse](rtsp-to-mse) | Play RTSP in browsers with Media Source Extensions over WebSocket |
| [rtsp-record-segments](rtsp-record-segments) | Record RTSP around the clock into fixed-length files (mini NVR) |
| [rtsp-record-schedule](rtsp-record-schedule) | Record RTSP only during daily time windows |
| [rtsp-record-event](rtsp-record-event) | Save a clip with pre-roll when an HTTP trigger fires |
| [rtsp-snapshot](rtsp-snapshot) | Save one JPEG/PNG picture of an RTSP camera |
| [rtsp-timelapse](rtsp-timelapse) | Build a time-lapse from key frames, without decoding |
| [rtsp-reconnect](rtsp-reconnect) | Read a camera for days: backoff, stall watchdog, one timeline |
| [rtsp-monitor](rtsp-monitor) | Watch many cameras: up/down, codec, fps, bitrate, JSON /status |

## RTMP

| Example | What it does |
| --- | --- |
| [rtmp-server](rtmp-server) | RTMP server: publish once, play many, GOP cache |
| [rtmp-record-server](rtmp-record-server) | Record every RTMP publisher into its own file |
| [rtmp-to-hls](rtmp-to-hls) | RTMP publishers to live HLS / LL-HLS |
| [rtmp-to-webrtc](rtmp-to-webrtc) | RTMP publishers to browsers over WebRTC, sub-second delay |
| [rtmp-to-rtmp](rtmp-to-rtmp) | Push one RTMP stream to several servers at once |
| [file-to-rtmp](file-to-rtmp) | Publish a file to RTMP in real time, optionally looped |

## DVR-IP (Xiongmai)

| Example | What it does |
| --- | --- |
| [dvrip-to-mkv](dvrip-to-mkv) | Record a DVR-IP camera into Matroska |
| [dvrip-to-http](dvrip-to-http) | Serve a DVR-IP camera as live MKV over HTTP |
| [dvrip-to-webrtc](dvrip-to-webrtc) | Play a DVR-IP camera in the browser over WebRTC, with G.711 sound |

## Files and containers

| Example | What it does |
| --- | --- |
| [file-remux](file-remux) | Convert between containers without re-encoding |
| [file-trim](file-trim) | Cut a part of a file without re-encoding |
| [file-concat](file-concat) | Join files with the same codecs into one |
| [file-split](file-split) | Cut a file into pieces at key frames |
| [file-to-hls](file-to-hls) | Package a file as VOD HLS (MPEG-TS segments) |
| [file-to-fmp4](file-to-fmp4) | Write fragmented MP4 (CMAF), one file or init + segments |
| [file-to-annexb](file-to-annexb) | Extract raw H.264/H.265 (Annex B) from a file or stream |
| [annexb-to-mkv](annexb-to-mkv) | Wrap raw H.264/H.265 (+ ADTS AAC) into MKV, MP4, TS or FLV |
| [file-to-webrtc](file-to-webrtc) | Loop a file to browsers over WebRTC as a live source |

## Building blocks: pubsub, pktque, avutil, relay

| Example | What it does |
| --- | --- |
| [pubsub-fanout](pubsub-fanout) | One source, many readers at their own pace (av/pubsub) |
| [pktque-filters](pktque-filters) | Packet filters: wait for key frame, fix time, pace (av/pktque) |
| [avutil-handler](avutil-handler) | Register your own formats and URL schemes with av/avutil |
| [relay-to-webrtc](relay-to-webrtc) | Many cameras to browsers over WebRTC (WHEP), on demand (av/relay) |
| [relay-to-hls](relay-to-hls) | Many cameras as HLS, packaged only while watched (av/relay) |

## Transcoding with FFmpeg

| Example | What it does |
| --- | --- |
| [ffmpeg-transcode](ffmpeg-transcode) | Re-encode through the ffmpeg CLI (G.711 to AAC, H.265 to H.264, scaling) |
| [ffmpeg-audio-transcode](ffmpeg-audio-transcode) | Audio to AAC in-process with cgo/ffmpeg and av/transcode |
| [ffmpeg-decode-jpeg](ffmpeg-decode-jpeg) | Decode video in-process with cgo/ffmpeg and save JPEGs |

## Naming

Directory names are lowercase kebab-case, and so are the commands they build:

- `<source>-to-<destination>` for a program that moves media from one format
  or protocol to another: `rtsp-to-hls`, `file-to-rtmp`, `annexb-to-mkv`.
  `file` is any file avutil can open; `relay` is a hub of many cameras.
- `<subject>-<action>` for everything else, where the subject is the
  protocol, container, codec or package the example is about: `rtsp-info`,
  `file-trim`, `h264-sps`, `pubsub-fanout`, `ffmpeg-transcode`.

The first word groups related examples in a directory listing.

## Requirements

- Go, as in [go.mod](../go.mod). All examples except the two below build
  with `CGO_ENABLED=0`.
- The `ffmpeg` command line for [rtsp-snapshot](rtsp-snapshot) and
  [ffmpeg-transcode](ffmpeg-transcode), which pipe media through it.
- [ffmpeg-audio-transcode](ffmpeg-audio-transcode) and
  [ffmpeg-decode-jpeg](ffmpeg-decode-jpeg) use the cgo bindings in
  [cgo/ffmpeg](../cgo/ffmpeg) and build only with `-tags ffmpeg`, cgo,
  pkg-config and the FFmpeg 4.0 or newer development libraries
  (`apt install pkg-config libavcodec-dev libavutil-dev libswresample-dev`,
  `brew install pkg-config ffmpeg`). Without the tag they are skipped by
  `go build ./example/...`; CI tests them with the tag.

## Tests

```sh
go build ./example/... && go vet ./example/...
go test ./example/...
```

Most examples have a test that runs them for real against local media or a
fake source from [internal/testmedia](internal/testmedia): an RTSP camera, a
DVR-IP device, RTMP servers started in the test and a WebRTC viewer. No
camera or network is needed. CI runs the build, vet and tests on every push.
