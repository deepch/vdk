# relay-to-webrtc

`relay-to-webrtc` serves many RTSP cameras to browsers over WebRTC with av/relay, which keeps one session per camera, reconnects after errors or silence, and with -ondemand connects a camera only while someone watches it. Players use WHEP (WebRTC-HTTP Egress Protocol): POST an SDP offer to /whep/{camera}, get the answer back, so OBS, GStreamer whepsrc and other WHEP players work as well as the bundled page.

Then open http://localhost:8080 and pick a camera.

## Run

From the repository root:

```sh
go run ./example/relay-to-webrtc -listen :8080 -ondemand \
    gate=rtsp://10.0.0.5/main yard=rtsp://10.0.0.6/main
```

## Flags

```
usage: relay-to-webrtc [-listen :8080] [-ondemand] name=rtsp://... ...
  -listen string
    	HTTP address (default "127.0.0.1:8080")
  -ondemand
    	connect a camera only while it has viewers
```

## Example

```sh
go run ./example/relay-to-webrtc -listen :8080 gate=rtsp://10.0.0.5/main
```

Output:

```
2026/12/06 22:20:23 stream "gate": connecting
2026/12/06 22:20:23 open http://:8080
```

Open the printed address in a browser. WHEP players POST their offer to http://localhost:8080/whep/gate.

## Test

```sh
go test ./example/relay-to-webrtc
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
