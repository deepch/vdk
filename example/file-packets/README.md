# file-packets

`file-packets` prints every packet of a media file, one line each, like ffprobe -show_packets: track, key frame flag, decode and presentation time, duration, size and the first bytes.

## Run

From the repository root:

```sh
go run ./example/file-packets -n 20 clip.ts
```

## Flags

```
usage: file-packets [-n packets] [-track i] [-bytes n] file-or-url
  -bytes int
    	how many leading data bytes to print (default 8)
  -n int
    	stop after this many packets (0: all)
  -track int
    	print only this track (-1: all) (default -1)
```

## Example

```sh
go run ./example/file-packets -n 6 clip.ts
```

Output:

```
#     track key          dts          pts        dur     size  data
0     0:H264 K          1.421        1.421      0.040    23312  00 00 5b 0c 65 88 84 ff
1     0:H264            1.461        1.461      0.040    14538  00 00 38 c6 41 9a 3b 1f
2     0:H264            1.501        1.501      0.040    13914  00 00 36 56 41 9a 4f 08
3     0:H264            1.541        1.541      0.040    13598  00 00 35 1a 41 9a 72 78
4     0:H264            1.581        1.581      0.040    13330  00 00 34 0e 41 9a 92 78
5     0:H264            1.621        1.621      0.040    13343  00 00 34 1b 41 9a b2 78
```

## Test

```sh
go test ./example/file-packets
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
