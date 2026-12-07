# rtsp-to-mp4

`rtsp-to-mp4` records an RTSP stream into an MP4 file. Recording starts at a key frame; tracks format/mp4 does not write (H.265, Opus) are dropped; G.711 is kept. It stops after -d or on Ctrl+C and always writes the MP4 index.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-mp4 -d 30s -o clip.mp4 rtsp://user:pass@192.168.1.10/stream
```

## Flags

```
usage: rtsp-to-mp4 [-d 10s] [-o out.mp4] rtsp://...
  -d duration
    	length of the recording (0: until Ctrl+C) (default 10s)
  -o string
    	output file (default "out.mp4")
```

## Example

```sh
go run ./example/rtsp-to-mp4 -d 30s -o clip.mp4 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:07 wrote clip.mp4
```

A camera with H.265 or Opus logs `track N: ... is not supported in MP4, dropped`; use rtsp-to-mkv for those.

## Test

```sh
go test ./example/rtsp-to-mp4
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
