# rtsp-record-schedule

`rtsp-record-schedule` records an RTSP camera only during daily time windows, e.g. business hours or the night shift. Outside the windows the camera is not even connected. Each window gives one Matroska file named after its start; a dropped connection is retried and continues in a new file.

## Run

From the repository root:

```sh
go run ./example/rtsp-record-schedule -window 08:00-12:30,13:30-18:00 -days mon-fri rtsp://...
go run ./example/rtsp-record-schedule -window 22:00-06:00 rtsp://...   # over midnight
```

## Flags

```
usage: rtsp-record-schedule [-window 08:00-18:00] [-days mon-fri] [-dir recordings] rtsp://...
  -days string
    	weekdays to record, e.g. mon-fri or sat,sun (empty: every day)
  -dir string
    	output directory (default "recordings")
  -window string
    	comma separated HH:MM-HH:MM windows, local time (default "08:00-18:00")
```

## Example

```sh
go run ./example/rtsp-record-schedule -window 03:00-04:00 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:15 idle until 2026-12-07 03:00:00
```

Inside a window it logs `recording <file> until <end>` instead.

## Test

```sh
go test ./example/rtsp-record-schedule
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
