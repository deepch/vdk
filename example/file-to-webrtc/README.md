# file-to-webrtc

`file-to-webrtc` plays a media file to any number of browsers over WebRTC as if it were a live camera: the file is read in real time in a loop and every viewer joins the same broadcast at the newest key frame. Handy as a test source for a WebRTC player, or as a looping screen.

Then open http://localhost:8080. The file needs H.264 video (or H.265 for browsers that decode it); Opus or 8 kHz G.711 audio is sent too, AAC is skipped. Encode without B-frames: WebRTC sends frames in decode order.

## Run

From the repository root:

```sh
go run ./example/file-to-webrtc -listen :8080 clip.mp4
```

## Flags

```
usage: file-to-webrtc [-listen :8080] file
  -listen string
    	HTTP address (default "127.0.0.1:8080")
```

## Example

```sh
go run ./example/file-to-webrtc -listen :8080 clip.mp4
```

Output:

```
2026/12/06 22:20:32 open http://:8080
2026/12/06 22:20:32 track 1: AAC cannot be sent over WebRTC, skipped
```

Open the printed address in a browser.

## Test

```sh
go test ./example/file-to-webrtc
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
