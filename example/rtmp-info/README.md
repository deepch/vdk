# rtmp-info

`rtmp-info` plays an RTMP stream and prints its tracks, the statistics of its first packets and the bytes received.

## Run

From the repository root:

```sh
go run ./example/rtmp-info rtmp://127.0.0.1/live/stream
```

## Flags

```
usage: rtmp-info [-n packets] rtmp://host/app/stream
  -n int
    	packets to read (default 250)
```

## Example

```sh
go run ./example/rtmp-info rtmp://127.0.0.1/live/test
```

Output:

```
ready in 1ms
track 0: H264 1280x720
track 1: AAC 48000 Hz, 2 ch
track 0: 87 packets, 25.0/s, 2 key frames
track 1: 163 packets, 46.9/s
received 1261497 bytes
```

## Test

```sh
go test ./example/rtmp-info
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
