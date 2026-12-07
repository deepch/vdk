# rtmp-record-server

`rtmp-record-server` accepts RTMP publishers and records every stream into its own file, named after the stream path and the time it started: publishing to rtmp://host/live/cam1 writes recordings/live_cam1_2026-12-06T10-00-00.mkv. Several streams record at once; a file is finished when its publisher disconnects, and on Ctrl+C the open files are finished before the program exits.

## Run

From the repository root:

```sh
go run ./example/rtmp-record-server -listen :1935 -dir recordings -format mkv
ffmpeg -re -i clip.mp4 -c copy -f flv rtmp://localhost/live/cam1
```

## Flags

```
usage: rtmp-record-server [-listen :1935] [-dir recordings] [-format mkv] [-timeout 10s]
  -dir string
    	output directory (default "recordings")
  -format string
    	container: mkv, flv, mp4 (H.264, AAC, G.711 only) or ts (default "mkv")
  -listen string
    	RTMP address (default ":1935")
  -timeout duration
    	end a recording when its publisher sends nothing this long (default 10s)
```

## Example

```sh
go run ./example/rtmp-record-server -listen :1935 -dir recordings
```

Output:

```
2026/12/06 22:23:30 publish to rtmp://:1935/app/stream
2026/12/06 22:23:30 recordings/live_cam1_2026-12-06T22-23-30.mkv: recording
2026/12/06 22:23:32 recordings/live_cam1_2026-12-06T22-23-30.mkv: done
```

## Test

```sh
go test ./example/rtmp-record-server
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
