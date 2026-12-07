# h264-nalus

`h264-nalus` lists the NAL units of every video frame: type, size and, for H.264 slices, the slice type (I, P, B). It reads the video track of any container (.mp4, .ts, .flv, .mkv, rtsp://...) or a raw Annex B elementary stream (.h264, .264, .h265, .265, .hevc).

Use it to see where SPS/PPS, SEI and IDR frames sit, whether a camera sends B-frames, or how many slices make up a picture.

## Run

From the repository root:

```sh
go run ./example/h264-nalus -n 10 clip.mp4
```

## Flags

```
usage: h264-nalus [-n frames] file-or-url
  -n int
    	stop after this many frames (0: all)
```

## Example

```sh
go run ./example/h264-nalus -n 4 clip.mp4
```

Output:

```
frame 0 0.000s key: SEI(624) IDR/I(23308)
frame 1 0.040s: slice/P(14534)
frame 2 0.080s: slice/P(13910)
frame 3 0.120s: slice/P(13594)
```

## Test

```sh
go test ./example/h264-nalus
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
