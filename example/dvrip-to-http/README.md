# dvrip-to-http

`dvrip-to-http` serves a DVR-IP (Xiongmai) camera over plain HTTP as live Matroska. Every request opens its own session to the device and gets the stream from the next key frame: VLC, ffplay, mpv or ffmpeg can open the URL, and so can any program that reads MKV from a pipe.

The path selects the stream: /live.mkv is the URL's stream, /extra.mkv the sub stream (Extra1).

## Run

From the repository root:

```sh
go run ./example/dvrip-to-http -listen :8080 dvrip://admin:password@192.168.1.10/Main
ffplay http://localhost:8080/live.mkv
ffmpeg -i http://localhost:8080/live.mkv -t 60 -c copy clip.mkv
```

## Flags

```
usage: dvrip-to-http [-listen :8080] dvrip://user:pass@host/Main
  -listen string
    	HTTP address (default "127.0.0.1:8080")
```

## Example

```sh
go run ./example/dvrip-to-http -listen :8080 dvrip://admin:password@192.168.1.10/Main
```

Output:

```
2026/12/06 22:20:18 play http://:8080/live.mkv
2026/12/06 22:20:18 127.0.0.1:61173: streaming Main
2026/12/06 22:20:20 127.0.0.1:61173: done: context canceled
```

The second and third lines appear for every player, e.g. `ffplay http://localhost:8080/live.mkv`.

## Test

```sh
go test ./example/dvrip-to-http
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
