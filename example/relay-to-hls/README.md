# relay-to-hls

`relay-to-hls` serves many RTSP cameras as HLS with av/relay and format/hls. HLS players poll instead of holding a connection, so the HLS packager of a camera starts with the first playlist request and stops after -idle without requests; with -ondemand the camera itself is only connected while that packager runs.

Play http://localhost:8080/hls/gate/index.m3u8, or open http://localhost:8080/?cam=gate.

## Run

From the repository root:

```sh
go run ./example/relay-to-hls -listen :8080 -ondemand \
    gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
```

## Flags

```
usage: relay-to-hls [-listen :8080] [-ondemand] [-idle 30s] [-part 0] name=rtsp://... ...
  -idle duration
    	stop packaging a camera after this long without requests (default 30s)
  -listen string
    	HTTP address (default "127.0.0.1:8080")
  -ondemand
    	connect a camera only while it is watched
  -part duration
    	LL-HLS part length, e.g. 200ms (0: plain HLS)
```

## Example

```sh
go run ./example/relay-to-hls -listen :8080 -idle 30s gate=rtsp://10.0.0.5/main
```

Output:

```
2026/12/06 22:20:25 stream "gate": connecting
2026/12/06 22:20:25 open http://:8080/?cam=gate
2026/12/06 22:20:25 gate: packaging avc1.42C00B,mp4a.40.2
2026/12/06 22:20:55 gate: no requests, stopping
```

## Test

```sh
go test ./example/relay-to-hls
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
