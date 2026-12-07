# rtmp-to-rtmp

`rtmp-to-rtmp` plays one RTMP stream and pushes it to several RTMP servers at once, e.g. YouTube, Twitch and a backup server. Each destination reads its own cursor of a shared pubsub queue: a slow or failing destination skips ahead or reconnects without delaying the others.

## Run

From the repository root:

```sh
go run ./example/rtmp-to-rtmp rtmp://localhost/live/in \
    rtmp://a.rtmp.youtube.com/live2/KEY1 rtmp://live.twitch.tv/app/KEY2
```

## Flags

```
usage: rtmp-to-rtmp [-retry 5s] rtmp://source rtmp://dest1 [rtmp://dest2 ...]
  -retry duration
    	wait before reconnecting a failed destination (default 5s)
```

## Example

```sh
go run ./example/rtmp-to-rtmp rtmp://localhost/live/in rtmp://localhost/live/a rtmp://backup:1935/live/b
```

Output:

```
2026/12/06 22:23:34 rtmp://backup:1935/live/b: dial tcp 10.0.0.9:1935: connect: connection refused; retrying in 5s
2026/12/06 22:23:34 rtmp://localhost/live/a: publishing
```

## Test

```sh
go test ./example/rtmp-to-rtmp
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
