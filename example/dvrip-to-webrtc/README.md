# dvrip-to-webrtc

`dvrip-to-webrtc` plays a DVR-IP (Xiongmai) camera in the browser over WebRTC, with sound: these cameras send G.711 A-law audio, which WebRTC carries as PCMA without transcoding. One device session feeds all viewers through a GOP cache, so a new tab shows a picture at once.

Then open http://localhost:8080 and click the video to unmute.

## Run

From the repository root:

```sh
go run ./example/dvrip-to-webrtc -listen :8080 dvrip://admin:password@192.168.1.10/Main
```

## Flags

```
usage: dvrip-to-webrtc [-listen :8080] dvrip://user:pass@host/Main
  -listen string
    	HTTP address (default "127.0.0.1:8080")
```

## Example

```sh
go run ./example/dvrip-to-webrtc -listen :8080 dvrip://admin:password@192.168.1.10/Main
```

Output:

```
2026/12/06 22:20:21 open http://:8080
```

Open the printed address in a browser.

## Test

```sh
go test ./example/dvrip-to-webrtc
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
