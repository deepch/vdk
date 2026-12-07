# rtsp-to-rtmp

`rtsp-to-rtmp` restreams an RTSP camera to an RTMP server: YouTube Live, Twitch, nginx-rtmp, SRS, MediaMTX or the rtmp-server example. Video is copied, not re-encoded; H.265 goes out as Enhanced RTMP. FLV has no G.711 or Opus, so such audio is dropped (see ffmpeg-transcode to turn it into AAC).

## Run

From the repository root:

```sh
go run ./example/rtsp-to-rtmp rtsp://192.168.1.10/stream rtmp://a.rtmp.youtube.com/live2/KEY
```

## Flags

```
usage: rtsp-to-rtmp rtsp://camera rtmp://server/app/stream
```

## Example

```sh
go run ./example/rtsp-to-rtmp rtsp://192.168.1.10/stream rtmp://localhost/live/cam
```

Output:

```
2026/12/06 22:20:07 publishing to rtmp://localhost/live/cam
2026/12/06 22:20:10 sent 33386 bytes in 3s
```

The last line appears when the program stops (Ctrl+C or the camera ends the stream).

## Test

```sh
go test ./example/rtsp-to-rtmp
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
