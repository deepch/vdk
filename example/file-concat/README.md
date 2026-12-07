# file-concat

`file-concat` joins media files with the same codecs into one, without re-encoding: e.g. the hourly files of a recorder into a day. Each file continues the timeline where the previous one ended. Files with different codec parameters (resolution, SPS/PPS) cannot be joined into one track and are rejected.

## Run

From the repository root:

```sh
go run ./example/file-concat -o day.mkv rec/2026-12-06T*.mkv
```

## Flags

```
usage: file-concat -o out.mkv input1 input2 ...
  -o string
    	output file (default "out.mkv")
```

## Example

```sh
go run ./example/file-concat -o day.mkv a.mp4 b.mp4
```

Output:

```
2026/12/06 22:18:35 a.mp4: 0s .. 9.985s
2026/12/06 22:18:35 b.mp4: 9.985s .. 19.97s
```

## Test

```sh
go test ./example/file-concat
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
