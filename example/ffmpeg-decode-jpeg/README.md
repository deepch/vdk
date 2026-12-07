# ffmpeg-decode-jpeg

`ffmpeg-decode-jpeg` decodes video in-process with the cgo FFmpeg bindings (cgo/ffmpeg) and saves pictures as JPEG with the Go standard library: one picture every -every of stream time, starting at a key frame, up to -n pictures. The decoded image.YCbCr can also go to any Go image processing (motion detection, thumbnails, overlays).

It needs cgo, the FFmpeg development libraries that cgo/ffmpeg targets (they include libavresample, which FFmpeg removed in version 5) and the ffmpeg build tag.

Without those libraries, rtsp-snapshot decodes through the ffmpeg command line.

## Run

From the repository root:

```sh
go run -tags ffmpeg ./example/ffmpeg-decode-jpeg -every 10s -n 6 -o thumb-%02d.jpg clip.mp4
```

## Flags

```
usage: ffmpeg-decode-jpeg [-every 10s] [-n 1] [-o frame-%03d.jpg] [-q 85] file-or-url
  -every duration
    	save a picture this often (default 10s)
  -n int
    	number of pictures (default 1)
  -o string
    	output name pattern with one %d (default "frame-%03d.jpg")
  -q int
    	JPEG quality 1-100 (default 85)
```

## Example

```sh
go run -tags ffmpeg ./example/ffmpeg-decode-jpeg -every 10s -n 3 -o thumb-%02d.jpg clip.mp4
```

The log looks like this (cgo/ffmpeg is not built in CI):

```
2026/12/06 10:00:00 thumb-01.jpg at 0s
2026/12/06 10:00:00 thumb-02.jpg at 10s
2026/12/06 10:00:00 thumb-03.jpg at 20s
```

[All examples](../README.md)
