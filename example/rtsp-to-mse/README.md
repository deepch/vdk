# rtsp-to-mse

`rtsp-to-mse` plays an RTSP camera in the browser through Media Source Extensions: fragmented MP4 over a WebSocket. The first message is the codecs string for MediaSource.isTypeSupported, then the init segment, then one fragment per frame. It works in every browser with MSE (iOS Safari 17.1+ via ManagedMediaSource) and keeps AAC audio, which WebRTC cannot carry.

Then open http://localhost:8080 (the stream is at ws://localhost:8080/ws).

## Run

From the repository root:

```sh
go run ./example/rtsp-to-mse -listen :8080 rtsp://192.168.1.10/stream
```

## Flags

```
usage: rtsp-to-mse [-listen :8080] rtsp://...
  -listen string
    	HTTP address (default "127.0.0.1:8080")
```

## Example

```sh
go run ./example/rtsp-to-mse -listen :8080 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:50 open http://:8080
```

Open the printed address in a browser.

## Test

```sh
go test ./example/rtsp-to-mse
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
