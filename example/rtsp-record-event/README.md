# rtsp-record-event

`rtsp-record-event` keeps the last seconds of an RTSP camera in memory and saves a clip when an event fires, so the clip shows what happened before the event too (pre-roll). An event is an HTTP request, e.g. from a motion sensor, a door bell or a camera's own HTTP alarm.

A trigger during a clip extends it instead of starting another one. Clips start at a key frame at least -pre before the trigger, when the buffer has one.

## Run

From the repository root:

```sh
go run ./example/rtsp-record-event -pre 5s -post 10s rtsp://192.168.1.10/stream
curl -X POST localhost:8080/trigger          # returns the clip name
curl -X POST 'localhost:8080/trigger?wait=1' # returns when it is written
```

## Flags

```
usage: rtsp-record-event [-listen :8080] [-dir events] [-pre 5s] [-post 10s] rtsp://...
  -dir string
    	output directory (default "events")
  -listen string
    	HTTP address for triggers (default "127.0.0.1:8080")
  -post duration
    	recording after the last trigger (default 10s)
  -pre duration
    	pre-roll: recording before the trigger (default 5s)
```

## Example

```sh
go run ./example/rtsp-record-event -pre 2s -post 2s rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:10 trigger with: curl -X POST http://127.0.0.1:8080/trigger
2026/12/06 22:20:15 saved event-2026-12-06T22-20-13.261.mkv
```

The `saved` line follows `curl -X POST 'localhost:8080/trigger?wait=1'`, which prints the same file name.

## Test

```sh
go test ./example/rtsp-record-event
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
