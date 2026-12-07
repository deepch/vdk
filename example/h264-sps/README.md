# h264-sps

`h264-sps` decodes H.264 parameter sets: profile, level, resolution, cropping and frame rate, the RFC 6381 codec tag (avc1.xxxxxx) and the AVCDecoderConfigurationRecord that MP4 and FLV store.

The parameter sets come from an Annex B file (.h264), from the sprop-parameter-sets of an SDP, or from hex.

## Run

From the repository root:

```sh
go run ./example/h264-sps camera.h264
go run ./example/h264-sps -sprop Z0LAHtkDxWhAAAADAEAAAAwDxYuS,aMuMsg==
go run ./example/h264-sps -sps 6742c01ed903c56840 -pps 68cb8cb2
```

## Flags

```
usage: h264-sps file.h264 | -sprop SPS,PPS | -sps hex -pps hex
  -pps string
    	PPS in hex
  -sprop string
    	sprop-parameter-sets from an SDP: base64 SPS,PPS
  -sps string
    	SPS in hex
```

## Example

```sh
go run ./example/h264-sps clip.h264
```

Output:

```
profile:     High (100)
level:       3.1
resolution:  1280x720
macroblocks: 80x45
frame rate:  25 (from VUI timing)
codec tag:   avc1.64001F
sprop:       Z2QAH6yyAKALdgIgAAADACAAAAZB4wZJ,aOvDyyLA
avcC:        0164001fffe100186764001facb200a00b760220000003002000000641e3064901000668ebc3cb22c0
```

## Test

```sh
go test ./example/h264-sps
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
