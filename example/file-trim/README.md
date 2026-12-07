# file-trim

`file-trim` cuts a part out of a media file without re-encoding, like ffmpeg -ss START -t LENGTH -c copy. The cut starts at the key frame at or before START, so the clip begins with a decodable picture, and the output timeline starts at 0. MP4 input seeks directly through its index; other containers are read up to START.

## Run

From the repository root:

```sh
go run ./example/file-trim -ss 1m30s -t 20s match.mp4 goal.mp4
go run ./example/file-trim -ss 10s recording.mkv rest.mkv
```

## Flags

```
usage: file-trim [-ss 0] [-t 0] input output
  -ss duration
    	start of the clip
  -t duration
    	length of the clip (0: to the end)
```

## Example

```sh
go run ./example/file-trim -ss 3s -t 4s clip.mp4 trim.mp4
```

It prints nothing on success; `file-info trim.mp4` shows the 4 seconds that start at the key frame at or before 3s.

## Test

```sh
go test ./example/file-trim
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
