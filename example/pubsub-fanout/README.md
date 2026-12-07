# pubsub-fanout

`pubsub-fanout` shows av/pubsub, the one-writer, many-readers queue that sits between a camera and everything that uses it. One source is read once and three consumers read the queue, each at its own pace:

- a recorder that writes a file from the cached key frame (Oldest),
- a statistics printer that joins live at the next key frame (Latest),
- a deliberately slow consumer that falls behind: the queue makes it skip to the newest key frame instead of blocking the others.

The source is any avutil URL or file; -re paces a file in real time.

## Run

From the repository root:

```sh
go run ./example/pubsub-fanout -d 10s -o copy.mkv rtsp://192.168.1.10/stream
```

## Flags

```
usage: pubsub-fanout [-d 10s] [-o fanout.mkv] [-re] file-or-url
  -d duration
    	run this long (default 10s)
  -o string
    	file the recorder writes (default "fanout.mkv")
  -re
    	read the input at its own speed (for files)
```

## Example

```sh
go run ./example/pubsub-fanout -d 4s -re -o copy.mkv clip.mp4
```

Output:

```
2026/12/06 22:18:38 stats: key frame at 0s, 1 packets so far
2026/12/06 22:18:40 stats: key frame at 2s, 145 packets so far
2026/12/06 22:18:42 stats: key frame at 4s, 289 packets so far
source 289 packets; recorder 289; stats 289; slow 40 (skipped ahead 0 times)
```

## Test

```sh
go test ./example/pubsub-fanout
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
