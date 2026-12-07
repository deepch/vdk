# aac-config

`aac-config` decodes an AAC AudioSpecificConfig, as found in an SDP (config=1190) or an MP4 esds box, or scans an ADTS file (.aac) and prints its configuration, frame count and duration.

## Run

From the repository root:

```sh
go run ./example/aac-config -config 1190
go run ./example/aac-config audio.aac
```

## Flags

```
usage: aac-config -config hex | aac-config file.aac
  -config string
    	AudioSpecificConfig in hex
```

## Example

```sh
go run ./example/aac-config -config 1190
```

Output:

```
object type: AAC LC (2)
sample rate: 48000 Hz (index 3)
channels:    2 (2ch)
codec tag:   mp4a.40.2
config:      1190
ADTS header: ff f1 4c 80 0d 7f cc (for a 100-byte frame)
```

With an ADTS file (`aac-config sound.aac`) it adds `frames:` and `duration:` lines.

## Test

```sh
go test ./example/aac-config
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
