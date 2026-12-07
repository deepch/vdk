# file-to-rtmp

`file-to-rtmp` publishes a media file to an RTMP server in real time, like ffmpeg -re -i file -c copy -f flv: a test stream for a player, a 24/7 loop channel with -loop, or a way to feed a server without a camera. The file is not re-encoded; it needs H.264 or H.265 video and AAC audio (MP4, FLV, TS or MKV).

## Run

From the repository root:

```sh
go run ./example/file-to-rtmp -loop clip.mp4 rtmp://localhost/live/test
```

## Flags

```
usage: file-to-rtmp [-loop] file rtmp://server/app/stream
  -loop
    	start over at the end of the file, forever
```

## Example

```sh
go run ./example/file-to-rtmp -loop clip.mp4 rtmp://localhost/live/test
```

Output:

```
2026/12/06 22:19:28 publishing clip.mp4 to rtmp://localhost/live/test
```

## Test

```sh
go test ./example/file-to-rtmp
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
