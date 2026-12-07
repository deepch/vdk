# rtsp-info

`rtsp-info` prints the tracks of an RTSP stream and statistics of its first packets: frame rate, GOP length and bitrate.

## Run

From the repository root:

```sh
go run ./example/rtsp-info rtsp://user:pass@192.168.1.10/stream
```

## Flags

```
usage: rtsp-info [-n packets] [-udp] rtsp://...
  -n int
    	packets to read (default 250)
  -timeout duration
    	RTSP read timeout (default 10s)
  -udp
    	ask for RTP over UDP
```

## Example

```sh
go run ./example/rtsp-info rtsp://127.0.0.1:8554/cam
```

Output:

```
ready in 600µs
track 0: H264 160x96
track 1: AAC 48000 Hz, 1 ch
track 0: 87 packets, 24.7/s, 55 kbit/s, 9 key frames (GOP ~9)
track 1: 163 packets, 46.7/s, 24 kbit/s
```

## Test

```sh
go test ./example/rtsp-info
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
