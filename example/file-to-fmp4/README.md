# file-to-fmp4

`file-to-fmp4` writes fragmented MP4 (CMAF) with format/fmp4: an init segment (ftyp, moov) followed by one moof+mdat fragment per GOP. Fragmented MP4 plays while it is still being written and is what MSE, DASH and HLS consume. Unlike format/mp4 it carries H.265 and Opus too.

A sample's duration is the distance to the next one, so the fragmenter holds the newest packet of each track back: the very last frame of the input is not written.

## Run

From the repository root:

```sh
go run ./example/file-to-fmp4 camera.mkv camera.mp4        # one file
go run ./example/file-to-fmp4 -split out camera.mkv         # out/init.mp4 + out/1.m4s ...
```

## Flags

```
usage: file-to-fmp4 input output.mp4 | file-to-fmp4 -split dir input
  -split string
    	write init.mp4 and one .m4s per fragment into this directory
```

## Example

```sh
go run ./example/file-to-fmp4 -split out clip.mp4
```

Output:

```
2026/12/06 22:18:36 wrote init segment and 5 fragments
```

## Test

```sh
go test ./example/file-to-fmp4
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
