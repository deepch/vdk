# rtmp-to-hls

`rtmp-to-hls` turns RTMP publishers into HLS streams: OBS or ffmpeg publishes to rtmp://host/live/NAME and browsers play http://host:8080/hls/live/NAME/index.m3u8. Several streams work at once; each one ends with its publisher. -part enables Low-Latency HLS.

## Run

From the repository root:

```sh
go run ./example/rtmp-to-hls -rtmp :1935 -http :8080
ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test
open http://localhost:8080/?stream=live/test
```

## Flags

```
usage: rtmp-to-hls [-rtmp :1935] [-http :8080] [-part 0]
  -http string
    	HTTP address players connect to (default "127.0.0.1:8080")
  -part duration
    	LL-HLS part length, e.g. 200ms (0: plain HLS)
  -rtmp string
    	RTMP address publishers connect to (default ":1935")
```

## Example

```sh
go run ./example/rtmp-to-hls -rtmp :1935 -http :8080
```

Output:

```
2026/12/06 22:20:52 publish to rtmp://:1935/live/NAME, watch http://:8080/?stream=live/NAME
2026/12/06 22:20:53 live/test: publishing avc1.64001F,mp4a.40.2
2026/12/06 22:20:54 live/test: ended
```

Publish with `ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test`, then open http://localhost:8080/?stream=live/test.

## Test

```sh
go test ./example/rtmp-to-hls
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
