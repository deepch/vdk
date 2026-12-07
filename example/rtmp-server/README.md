# rtmp-server

`rtmp-server` is a small RTMP server: OBS, ffmpeg or a camera publishes to rtmp://host/app/stream and any number of players watch the same URL. Every stream has a pubsub queue with the newest GOP, so a player that joins gets a picture at once.

## Run

From the repository root:

```sh
go run ./example/rtmp-server -listen :1935
ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test
ffplay rtmp://localhost/live/test
```

## Flags

```
usage: rtmp-server [-listen :1935]
  -listen string
    	RTMP address (default ":1935")
```

## Example

```sh
go run ./example/rtmp-server -listen :1935
```

Output:

```
2026/12/06 22:19:27 listening on rtmp://:1935
2026/12/06 22:19:28 publish /live/test: [H264 AAC]
2026/12/06 22:19:30 play /live/test: 127.0.0.1:60930
2026/12/06 22:19:31 publish /live/test: ended
```

Publish with `ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/test` (or file-to-rtmp), play with `ffplay rtmp://localhost/live/test`.

## Test

```sh
go test ./example/rtmp-server
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
