# file-info

`file-info` prints the tracks of a media file and statistics of its packets: duration, frame rate, GOP length and bitrate per track.

Any input avutil can open works: .mp4, .ts, .flv, .mkv, .webm, .aac files and rtsp://, rtmp:// or dvrip:// URLs (use -n to stop a live stream).

## Run

From the repository root:

```sh
go run ./example/file-info clip.mp4
```

## Flags

```
usage: file-info [-n packets] file-or-url
  -n int
    	stop after this many packets (0: read to the end)
```

## Example

```sh
go run ./example/file-info clip.mp4
```

Output:

```
input: clip.mp4
track 0: H264 1280x720 (avc1.64001F)
track 1: AAC 48000 Hz 2ch (mp4a.40.2)
track 0: 250 packets, 10s, 25.0/s, 2722 kbit/s, 5 key frames (GOP 50)
track 1: 469 packets, 10.005s, 46.9/s, 128 kbit/s
```

## Test

```sh
go test ./example/file-info
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
