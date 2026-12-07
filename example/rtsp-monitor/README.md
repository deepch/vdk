# rtsp-monitor

`rtsp-monitor` watches many RTSP cameras at once and reports whether each one is up, with its codec, resolution, frame rate and bitrate. It prints a table every -interval and serves the same data as JSON at /status for a dashboard or an alerting script.

## Run

From the repository root:

```sh
go run ./example/rtsp-monitor -listen :8080 gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
curl localhost:8080/status
```

## Flags

```
usage: rtsp-monitor [-listen :8080] [-interval 10s] [name=]rtsp://... ...
  -interval duration
    	print the table this often (default 10s)
  -listen string
    	serve JSON status on this HTTP address, e.g. :8080
```

## Example

```sh
go run ./example/rtsp-monitor -listen :8080 gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
```

Output:

```
CAMERA  STATE                                                    CODECS            FPS   KBIT/S  RECONNECTS
gate    up                                                       H264 160x96, AAC  23.9  70      0
yard    DOWN dial tcp 10.0.0.6:554: connect: connection refused                    0.0   0       1
```

`curl localhost:8080/status` returns the same data as JSON.

## Test

```sh
go test ./example/rtsp-monitor
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
