# rtsp-to-rtmp

`rtsp-to-rtmp` restreams an RTSP camera to an RTMP server: YouTube Live, Twitch, nginx-rtmp, SRS, MediaMTX or the rtmp-server example. Video is copied, not re-encoded; H.265 goes out as Enhanced RTMP. Opus audio is dropped (FLV has no Opus), and so is G.711 unless `-g711` is given: YouTube and Twitch expect AAC (see [ffmpeg-transcode](../ffmpeg-transcode) to turn G.711 into AAC), while ffmpeg and the [rtmp-server](../rtmp-server) example take G.711 as it is.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-rtmp rtsp://192.168.1.10/stream rtmp://a.rtmp.youtube.com/live2/KEY
```

## Flags

```
usage: rtsp-to-rtmp [-g711] rtsp://camera rtmp://server/app/stream
  -g711
    	send G.711 audio too (not for YouTube or Twitch)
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
