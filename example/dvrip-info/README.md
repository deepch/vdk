# dvrip-info

`dvrip-info` logs in to a DVR-IP (Xiongmai, NetSurveillance, "Sofia") camera or recorder, prints the tracks of its live stream and statistics of the first packets.

The URL is dvrip://user:password@host[:port]/stream[?channel=N]; the stream is Main or Extra1, the channel selects a camera of a recorder.

## Run

From the repository root:

```sh
go run ./example/dvrip-info dvrip://admin:password@192.168.1.10:34567/Main
```

## Flags

```
usage: dvrip-info [-n packets] [-noaudio] [-synctime] dvrip://user:pass@host/Main
  -n int
    	packets to read (default 250)
  -noaudio
    	do not demux audio
  -synctime
    	set the device clock to the local time
```

## Example

```sh
go run ./example/dvrip-info dvrip://admin:@192.168.1.10/Main
```

Output:

```
ready in 1ms
track 0: H264 160x96
track 1: PCM_ALAW 8000 Hz, 1 ch
track 0: 40 packets, 25.0/s, 55 kbit/s, 4 key frames (GOP ~10)
track 1: 20 packets, 12.5/s, 67 kbit/s
```

## Test

```sh
go test ./example/dvrip-info
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
