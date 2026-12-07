# avutil-handler

`avutil-handler` extends av/avutil with formats of your own. avutil picks a muxer or demuxer by URL scheme or file extension from a list of handlers; format.RegisterAll adds the built-in ones and Handlers.Add adds more. This program registers two:

- ".h264" and ".h265": a muxer that writes an Annex B elementary stream (the video track only),
- "null:": a muxer that writes nothing and counts packets, like ffmpeg -f null, to measure how fast a source can be read.

After that avutil.Create and avutil.CopyFile work with them like with any built-in format.

## Run

From the repository root:

```sh
go run ./example/avutil-handler clip.mp4 clip.h264
go run ./example/avutil-handler rtsp://192.168.1.10/stream null:
```

## Flags

```
usage: avutil-handler input output.h264|output.h265|null:
```

## Example

```sh
go run ./example/avutil-handler clip.mp4 null:
```

Output:

```
null: 2 tracks, 719 packets, 3562366 bytes, 9.984s of media
2026/12/06 22:18:37 copied in 1ms
```

## Test

```sh
go test ./example/avutil-handler
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
