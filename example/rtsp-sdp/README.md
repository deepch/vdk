# rtsp-sdp

`rtsp-sdp` asks an RTSP server for its session description (OPTIONS and DESCRIBE only, nothing is played) and prints what the client understood of every media: codec, payload type, clock rate, control URL and the parameter sets carried in the SDP.

## Run

From the repository root:

```sh
go run ./example/rtsp-sdp rtsp://user:pass@192.168.1.10/stream
```

## Flags

```
usage: rtsp-sdp [-v] rtsp://...
  -v	also print the RTSP dialogue with the raw SDP
```

## Example

```sh
go run ./example/rtsp-sdp rtsp://127.0.0.1:8554/cam
```

Output:

```
media 0: video H264, payload type 96, clock 90000 Hz
  control: track0
  sprop: Z0LAC9kCjbARAAADAAEAAAMAMg8UKkg=
  sprop: aMuDyyA=
media 1: audio AAC, payload type 97, clock 48000 Hz
  control: track1
  config: 1188
```

## Test

```sh
go test ./example/rtsp-sdp
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
