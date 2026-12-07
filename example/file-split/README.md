# file-split

`file-split` cuts a media file into pieces of about -segment each, without re-encoding. Every piece starts at a key frame, so it plays on its own, and its timeline starts at 0. Useful to upload a long recording in parts or to feed a tool that wants short clips.

## Run

From the repository root:

```sh
go run ./example/file-split -segment 5m -o part-%03d.mp4 recording.mkv
```

## Flags

```
usage: file-split [-segment 1m] [-o part-%03d.mkv] input
  -o string
    	output name pattern with one %d (default "part-%03d.mkv")
  -segment duration
    	minimum length of a piece; it ends at the next key frame (default 1m0s)
```

## Example

```sh
go run ./example/file-split -segment 4s -o part-%03d.mp4 clip.mp4
```

Output:

```
part-001.mp4
part-002.mp4
part-003.mp4
```

## Test

```sh
go test ./example/file-split
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
