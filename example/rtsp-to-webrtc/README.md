# rtsp-to-webrtc

`rtsp-to-webrtc` plays one RTSP camera in any number of browsers: one RTSP session, a GOP cache, and one WebRTC peer per browser tab.

Then open http://localhost:8080. RTSPtoWebRTC is the full version of this program, with reconnects, many cameras and on-demand streams. WebRTC carries H.264, H.265 (where the browser supports it), Opus and 8 kHz G.711; AAC audio is skipped.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-webrtc -listen :8080 rtsp://user:pass@192.168.1.10/stream
```

## Flags

```
usage: rtsp-to-webrtc [-listen :8080] [-stun url] rtsp://...
  -listen string
    	HTTP address (default "127.0.0.1:8080")
  -stun string
    	STUN server for peers outside the LAN, e.g. stun:stun.l.google.com:19302
```

## Example

```sh
go run ./example/rtsp-to-webrtc -listen :8080 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:50 open http://:8080
```

Open the printed address in a browser. A camera with AAC audio also logs `track 1: AAC cannot be sent over WebRTC, skipped`.

## Test

```sh
go test ./example/rtsp-to-webrtc
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
