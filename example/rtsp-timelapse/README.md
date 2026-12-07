# rtsp-timelapse

`rtsp-timelapse` builds a time-lapse video from an RTSP camera without decoding anything: every -every it takes the next key frame and appends it to the output as one frame at -fps. Key frames decode on their own, so the result plays anywhere. A day at one frame a minute is a one-minute video at 24 fps.

Stop with Ctrl+C or -frames; the file is finished either way.

## Run

From the repository root:

```sh
go run ./example/rtsp-timelapse -every 1m -fps 24 -o day.mkv rtsp://192.168.1.10/stream
```

## Flags

```
usage: rtsp-timelapse [-every 10s] [-fps 25] [-frames 0] [-o timelapse.mkv] rtsp://...
  -every duration
    	take a frame this often (camera time) (default 10s)
  -fps int
    	frame rate of the output (default 25)
  -frames int
    	stop after this many frames (0: until Ctrl+C)
  -o string
    	output file (.mkv, .mp4 or .ts) (default "timelapse.mkv")
```

## Example

```sh
go run ./example/rtsp-timelapse -every 1s -frames 3 -o tl.mkv rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:11 frame 1
2026/12/06 22:19:12 frame 2
2026/12/06 22:19:13 frame 3
2026/12/06 22:19:13 wrote 3 frames to tl.mkv
```

## Test

```sh
go test ./example/rtsp-timelapse
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
