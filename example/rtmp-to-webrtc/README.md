# rtmp-to-webrtc

`rtmp-to-webrtc` is a low-latency WebRTC relay for RTMP publishers: OBS or ffmpeg publishes to rtmp://host/live/NAME and browsers watch with well under a second of delay at http://host:8080/?stream=live/NAME.

WebRTC has no AAC, so only the video of a usual RTMP stream reaches the browser; publish without B-frames (x264 "zerolatency" tune or OBS "Baseline" profile), as WebRTC sends frames in decode order.

## Run

From the repository root:

```sh
go run ./example/rtmp-to-webrtc -rtmp :1935 -http :8080
ffmpeg -re -i clip.mp4 -c:v libx264 -tune zerolatency -c:a aac -f flv rtmp://localhost/live/test
```

## Flags

```
usage: rtmp-to-webrtc [-rtmp :1935] [-http :8080]
  -http string
    	HTTP address browsers connect to (default "127.0.0.1:8080")
  -rtmp string
    	RTMP address publishers connect to (default ":1935")
```

## Example

```sh
go run ./example/rtmp-to-webrtc -rtmp :1935 -http :8080
```

Output:

```
2026/12/06 22:20:55 publish to rtmp://:1935/live/NAME, watch http://:8080/?stream=live/NAME
2026/12/06 22:20:55 live/test: publishing [H264 AAC]
2026/12/06 22:20:57 live/test: ended
```

## Test

```sh
go test ./example/rtmp-to-webrtc
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
