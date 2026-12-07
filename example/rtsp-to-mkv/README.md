# rtsp-to-mkv

`rtsp-to-mkv` records an RTSP stream into Matroska. Unlike MP4, Matroska holds H.265 and Opus (and G.711), so most camera streams fit as they are. With -o - the stream goes to stdout as live Matroska, every frame flushed at once, ready for a player.

A file gets Cues (seek index) and a duration when the recording ends after -d, on Ctrl+C, or when the camera changes its codec parameters.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-mkv -o cam.mkv rtsp://user:pass@192.168.1.10/stream
go run ./example/rtsp-to-mkv -o - rtsp://192.168.1.10/stream | ffplay -
```

## Flags

```
usage: rtsp-to-mkv [-d 0] [-o out.mkv|-] [-noaudio] rtsp://...
  -d duration
    	length of the recording (0: until Ctrl+C)
  -noaudio
    	record video only
  -o string
    	output file, - for stdout (default "out.mkv")
```

## Example

```sh
go run ./example/rtsp-to-mkv -d 1m -o cam.mkv rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:07 recording 2 tracks (live: false)
```

## Test

```sh
go test ./example/rtsp-to-mkv
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
