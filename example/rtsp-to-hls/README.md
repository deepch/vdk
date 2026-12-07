# rtsp-to-hls

`rtsp-to-hls` serves an RTSP camera as live HLS with fMP4 (CMAF) segments, playable in Safari, iOS and, with hls.js, every browser. With -part it becomes Low-Latency HLS: partial segments and blocking playlist reloads bring the delay down to about a second.

Open http://localhost:8080 or play http://localhost:8080/hls/index.m3u8. format/hls takes H.264 or H.265 video and AAC or Opus audio; other audio (G.711) is dropped.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-hls -listen :8080 rtsp://192.168.1.10/stream
go run ./example/rtsp-to-hls -part 200ms rtsp://192.168.1.10/stream
```

## Flags

```
usage: rtsp-to-hls [-listen :8080] [-segment 2s] [-part 0] rtsp://...
  -listen string
    	HTTP address (default "127.0.0.1:8080")
  -part duration
    	LL-HLS part length, e.g. 200ms (0: plain HLS)
  -segment duration
    	minimum segment length; segments end at key frames (default 2s)
```

## Example

```sh
go run ./example/rtsp-to-hls -listen :8080 -part 200ms rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:48 open http://:8080 or play http://:8080/hls/index.m3u8
2026/12/06 22:20:48 codecs: avc1.42C00B,mp4a.40.2
```

Open the printed address in a browser. Safari plays HLS natively; other browsers use hls.js from the page.

## Test

```sh
go test ./example/rtsp-to-hls
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
