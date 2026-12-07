# rtsp-reconnect

`rtsp-reconnect` shows how to keep reading a camera for days: it reconnects with exponential backoff after errors, treats a silent camera (no packets for -stall) as an error, follows codec changes, and gives the consumer one continuous timeline across reconnects. It feeds a pubsub queue, the usual hand-off to recorders and viewers, and logs the state.

av/relay packages the same logic for many cameras; this is the single-camera version to copy into your own program.

## Run

From the repository root:

```sh
go run ./example/rtsp-reconnect -stall 5s rtsp://192.168.1.10/stream
```

## Flags

```
usage: rtsp-reconnect [-stall 10s] [-backoff 1s] [-maxbackoff 30s] rtsp://...
  -backoff duration
    	first wait before reconnecting (default 1s)
  -maxbackoff duration
    	longest wait before reconnecting (default 30s)
  -stall duration
    	reconnect when the camera is silent this long (default 10s)
```

## Example

```sh
go run ./example/rtsp-reconnect -stall 5s rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:19:20 connecting
2026/12/06 22:19:20 connected: 2 tracks
2026/12/06 22:19:20 key frame at 0s
2026/12/06 22:19:21 key frame at 400ms
2026/12/06 22:19:21 key frame at 800ms
...
```

After a network error or a silent camera it logs the error, waits (1s, 2s, 4s ... up to -max) and connects again; the `key frame at` times continue without a jump back.

## Test

```sh
go test ./example/rtsp-reconnect
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
