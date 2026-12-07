# rtsp-to-http-flv

`rtsp-to-http-flv` serves an RTSP camera as HTTP-FLV: one long HTTP response per viewer carrying FLV tags as they arrive. flv.js and mpegts.js play it in a browser with about a second of latency; VLC, ffplay and OBS open the URL directly. G.711 camera audio is dropped unless `-g711` is given: ffplay and VLC play it, but flv.js stops on it.

One RTSP session feeds a pubsub queue that keeps the newest GOP, so every viewer starts at a key frame without waiting.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-http-flv -listen :8080 rtsp://192.168.1.10/stream
ffplay http://localhost:8080/live.flv      # or open http://localhost:8080
```

## Flags

```
usage: rtsp-to-http-flv [-listen :8080] [-g711] rtsp://...
  -g711
    	keep G.711 audio (ffplay, VLC; not flv.js)
  -listen string
    	HTTP address (default "127.0.0.1:8080")
```

## Example

```sh
go run ./example/rtsp-to-http-flv -listen :8080 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:46 open http://:8080 or play http://:8080/live.flv
```

Open the printed address in a browser. The page plays the stream with mpegts.js; `ffplay http://localhost:8080/live.flv` works too.

## Test

```sh
go test ./example/rtsp-to-http-flv
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
