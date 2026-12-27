# srt-info

`srt-info` prints the tracks of an MPEG-TS stream over SRT and statistics of its first packets: frame rate, GOP length and bitrate. It reads [format/srt](../../format/srt) the way a WebRTC gateway would: `srt.Dial`, then `OutgoingPacketQueue` and `Signals`, the same shape as `format/rtspv2`.

## Run

From the repository root, as a caller (pull from an SRT server such as MediaMTX, SRS or `srt-live-transmit`):

```sh
go run ./example/srt-info 'srt://127.0.0.1:9000?streamid=read:cam1&latency=200'
```

As a listener (ffmpeg, OBS or a hardware encoder publishes to this process):

```sh
go run ./example/srt-info 'srt://:9000?mode=listener&streamid=publish:cam1&passphrase=0123456789abc'
ffmpeg -re -i clip.mp4 -c copy -f mpegts 'srt://127.0.0.1:9000?streamid=publish:cam1&passphrase=0123456789abc&pkt_size=1316'
```

The URL takes the keys of `srt-live-transmit`: `streamid`, `passphrase`, `pbkeylen`, `latency` (ms), `conntimeo` (ms), and `mode=caller|listener`.

## Flags

```
usage: srt-info [-n packets] [-timeout d] 'srt://host:port?streamid=...&passphrase=...&latency=...&mode=caller|listener'
  -n int
    	packets to read (default 250)
  -timeout duration
    	no-data timeout, and the wait for a caller in listener mode (default 10s)
```

## Example

```sh
ffmpeg -re -f lavfi -i testsrc=size=640x360:rate=25 -f lavfi -i sine=sample_rate=48000 \
  -c:v libx265 -c:a aac -f mpegts 'srt://127.0.0.1:9000?mode=listener&pkt_size=1316' &
go run ./example/srt-info -n 300 'srt://127.0.0.1:9000?latency=200'
```

Output:

```
ready in 1.5913s, stream id ""
track 0: H265 640x360
track 1: AAC 48000 Hz, 1 ch
track 0: 112 packets, 25.0/s, 39 kbit/s, 1 key frames (GOP ~112)
track 1: 188 packets, 46.9/s, 70 kbit/s
```

## Test

```sh
go test ./example/srt-info
```

The test serves a clip from [format/srt/testdata](../../format/srt/testdata) with a local gosrt listener, no SRT server needed.

[All examples](../README.md)
