# rtsp-record-segments

`rtsp-record-segments` records an RTSP camera around the clock into files of a fixed length, like a small NVR. A new file starts at the first key frame after -segment, so every file plays on its own; files are named after the wall-clock time of their first frame, and only the newest -keep files are kept.

-format picks the container: mkv (any camera codec), mp4 (H.264 and AAC only) or ts. When the camera changes its codec parameters the current file is closed and the next one starts with the new ones.

## Run

From the repository root:

```sh
go run ./example/rtsp-record-segments -dir rec -segment 10m -keep 144 rtsp://192.168.1.10/stream
```

## Flags

```
usage: rtsp-record-segments [-dir recordings] [-format mkv] [-segment 10m] [-keep 0] rtsp://...
  -dir string
    	output directory (default "recordings")
  -format string
    	container: mkv, mp4 or ts (default "mkv")
  -keep int
    	keep only the newest N files (0: keep all)
  -segment duration
    	file length (default 10m0s)
```

## Example

```sh
go run ./example/rtsp-record-segments -dir rec -segment 2s -keep 2 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:13 recording rec/2026-12-06T22-19-13.mkv
2026/12/06 22:19:15 closed rec/2026-12-06T22-19-13.mkv
2026/12/06 22:19:15 recording rec/2026-12-06T22-19-15.mkv
2026/12/06 22:19:17 closed rec/2026-12-06T22-19-15.mkv
2026/12/06 22:19:17 recording rec/2026-12-06T22-19-17.mkv
2026/12/06 22:19:20 closed rec/2026-12-06T22-19-17.mkv
2026/12/06 22:19:20 removing rec/2026-12-06T22-19-13.mkv
```

## Test

```sh
go test ./example/rtsp-record-segments
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
