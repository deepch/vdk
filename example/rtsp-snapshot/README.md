# rtsp-snapshot

`rtsp-snapshot` saves one picture of an RTSP camera. It waits for the next key frame, wraps it with the parameter sets into an Annex B elementary stream and lets the ffmpeg command line decode it to JPEG or PNG. No cgo is involved; with -o name.h264 (or .h265) the key frame is saved as it is and ffmpeg is not needed.

## Run

From the repository root:

```sh
go run ./example/rtsp-snapshot -o snap.jpg rtsp://192.168.1.10/stream
go run ./example/rtsp-snapshot -o snap.jpg -width 320 rtsp://...  # thumbnail
```

## Flags

```
usage: rtsp-snapshot [-o snapshot.jpg] [-width 0] rtsp://...
  -o string
    	output: .jpg, .png, or .h264/.h265 for the raw key frame (default "snapshot.jpg")
  -timeout duration
    	give up after this long (default 15s)
  -width int
    	scale to this width, keeping the aspect ratio (0: original)
```

## Example

```sh
go run ./example/rtsp-snapshot -o snap.jpg rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:11 wrote snap.jpg
```

Needs the `ffmpeg` command line in `PATH`. Not with `-o name.h264` or `-o name.h265`.

## Test

```sh
go test ./example/rtsp-snapshot
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
