# ffmpeg-audio-transcode

`ffmpeg-audio-transcode` converts audio in-process with the cgo FFmpeg bindings (cgo/ffmpeg) and av/transcode, while video is copied: e.g. the G.711 track of a camera becomes AAC so that browsers (MSE, HLS, flv.js) and services such as YouTube play the sound. transcode.Demuxer wraps the source and does the work inside ReadPacket.

It needs cgo, pkg-config, the FFmpeg development libraries (FFmpeg 4.0 or newer, see [cgo/ffmpeg](../../cgo/ffmpeg)) and the ffmpeg build tag.

Without those libraries, ffmpeg-transcode does the same through the ffmpeg command line.

## Run

From the repository root:

```sh
go run -tags ffmpeg ./example/ffmpeg-audio-transcode camera.mkv camera.mp4
go run -tags ffmpeg ./example/ffmpeg-audio-transcode rtsp://cam/stream rtmp://localhost/live/cam
```

## Flags

```
usage: ffmpeg-audio-transcode [-ab 64000] input output
  -ab int
    	AAC bitrate in bit/s (default 64000)
```

## Example

```sh
go run -tags ffmpeg ./example/ffmpeg-audio-transcode camera.mkv camera.mp4
```

The log looks like this:

```
2026/12/06 10:00:00 track 1: PCM_ALAW -> AAC
```

[All examples](../README.md)
