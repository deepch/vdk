# file-remux

`file-remux` converts between containers without re-encoding, like ffmpeg -i in -c copy out: the extensions pick the formats. Tracks the output cannot hold are dropped with a message; -vn and -an drop all video or audio.

Inputs: .mp4 .ts .flv .mkv .webm .aac and rtsp:// rtmp:// dvrip:// URLs. Outputs: .mp4 (H.264, AAC, G.711), .ts (H.264, H.265, AAC), .flv (H.264, H.265, AAC, G.711), .mkv (H.264, H.265, AAC, G.711, PCM, Opus), .aac (AAC).

## Run

From the repository root:

```sh
go run ./example/file-remux clip.ts clip.mp4
go run ./example/file-remux camera.mkv camera.flv
go run ./example/file-remux -vn clip.mp4 sound.aac
go run ./example/file-remux rtsp://192.168.1.10/stream live.ts   # Ctrl+C to stop
```

## Flags

```
usage: file-remux [-vn] [-an] input output
  -an
    	drop audio
  -vn
    	drop video
```

## Example

```sh
go run ./example/file-remux clip.ts clip.mkv
```

Output:

```
2026/12/06 22:18:35 wrote 720 packets to clip.mkv
```

Tracks the output cannot hold are reported, e.g. `track 0: H265 does not fit in .mp4, dropped`.

## Test

```sh
go test ./example/file-remux
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
