# file-to-annexb

`file-to-annexb` extracts the video track of a media file or a live source as a raw H.264 or H.265 elementary stream (Annex B: NAL units with 00 00 00 01 start codes), the input format of hardware decoders, analyzers and ffmpeg -f h264. Parameter sets (VPS, SPS, PPS) are written before every key frame, so playback can start at any of them.

## Run

From the repository root:

```sh
go run ./example/file-to-annexb clip.mp4 clip.h264
go run ./example/file-to-annexb -n 250 rtsp://192.168.1.10/stream cam.h265
```

## Flags

```
usage: file-to-annexb [-n frames] input output.h264|output.h265|-
  -n int
    	stop after this many frames (0: all)
```

## Example

```sh
go run ./example/file-to-annexb clip.mp4 clip.h264
```

Output:

```
2026/12/06 22:18:36 wrote 250 H264 frames
```

## Test

```sh
go test ./example/file-to-annexb
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
