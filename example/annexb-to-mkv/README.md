# annexb-to-mkv

`annexb-to-mkv` wraps raw elementary streams into a container: an H.264 or H.265 Annex B file (from an encoder, a hardware camera module or ffmpeg -f h264) and, optionally, an ADTS AAC file. Annex B has no timestamps, so frames get them from -fps; AAC frames carry their own sample count. The output extension picks the container (.mkv, .mp4 for H.264 only, .ts, .flv).

## Run

From the repository root:

```sh
go run ./example/annexb-to-mkv -fps 30 -o out.mkv camera.h264
go run ./example/annexb-to-mkv -fps 25 -audio sound.aac -o out.mp4 video.h264
```

## Flags

```
usage: annexb-to-mkv [-fps 25] [-audio a.aac] [-o out.mkv] video.h264
  -audio string
    	ADTS AAC file to add
  -fps float
    	video frame rate (default 25)
  -hevc
    	the input is H.265 (default: by extension .h265/.265/.hevc)
  -o string
    	output file (default "out.mkv")
```

## Example

```sh
go run ./example/annexb-to-mkv -fps 25 -o out.mkv clip.h264
```

Output:

```
2026/12/06 22:18:36 wrote out.mkv
```

## Test

```sh
go test ./example/annexb-to-mkv
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
