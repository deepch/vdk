# dvrip-to-mkv

`dvrip-to-mkv` records a DVR-IP (Xiongmai) camera into Matroska with dvrip.Client.Record: H.264 or H.265 with G.711 A-law audio, as the device sends it. A recording starts at a key frame and ends after -d, on Ctrl+C, or when the device ends the stream. When the device changes its video parameters (e.g. a new resolution set in its web page), Record stops and the next file continues with the new ones.

Files are named after the time they start: cam-2026-12-06T10-00-00.000.mkv.

## Run

From the repository root:

```sh
go run ./example/dvrip-to-mkv -d 1m dvrip://admin:password@192.168.1.10/Main
```

## Flags

```
usage: dvrip-to-mkv [-d 0] [-dir .] [-prefix cam] [-noaudio] dvrip://user:pass@host/Main
  -d duration
    	length of the recording (0: until Ctrl+C)
  -dir string
    	output directory (default ".")
  -noaudio
    	record video only
  -prefix string
    	file name prefix (default "cam")
```

## Example

```sh
go run ./example/dvrip-to-mkv -d 1m dvrip://admin:password@192.168.1.10/Main
```

Output:

```
2026/12/06 22:19:26 wrote cam-2026-12-06T22-19-24.910.mkv
```

## Test

```sh
go test ./example/dvrip-to-mkv
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
