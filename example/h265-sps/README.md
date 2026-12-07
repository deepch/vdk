# h265-sps

`h265-sps` decodes H.265 (HEVC) parameter sets: profile, level, resolution and frame rate, the RFC 6381 codec tag (hvc1...) that MSE and HLS want, and the HEVCDecoderConfigurationRecord (hvcC) of MP4 and MKV.

The parameter sets come from an Annex B file (.h265, .hevc) or from the sprop-vps, sprop-sps and sprop-pps of an SDP.

## Run

From the repository root:

```sh
go run ./example/h265-sps camera.h265
go run ./example/h265-sps -vps QAEMAf//... -sps QgEBAWAA... -pps RAHA...
```

## Flags

```
usage: h265-sps file.h265 | -vps b64 -sps b64 -pps b64
  -pps string
    	PPS in base64 (sprop-pps)
  -sps string
    	SPS in base64 (sprop-sps)
  -vps string
    	VPS in base64 (sprop-vps)
```

## Example

```sh
go run ./example/h265-sps clip.h265
```

Output:

```
profile:    Main (1)
tier:       Main
level:      3.1
resolution: 1280x720
frame rate: not signalled
codec tag:  hvc1.1.6.L93.90
sprop:      sprop-vps=QAEMAf//AWAAAAMAkAAAAwAAAwBdlZgJ;sprop-sps=QgEBAWAAAAMAkAAAAwAAAwBdoAKAgC0WWVmkkyvAWnCAAAADAIAAAAyE;sprop-pps=RAHBcrRiQA==
hvcC:       0101600000009000000000005df000fcfdf8f800000f03a00001001840010c01ffff0160...
```

## Test

```sh
go test ./example/h265-sps
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
