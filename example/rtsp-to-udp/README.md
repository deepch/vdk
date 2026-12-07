# rtsp-to-udp

`rtsp-to-udp` re-sends an RTSP camera as MPEG-TS over UDP, the way IPTV head-ends and many video walls and decoders expect it. Seven TS packets (1316 bytes) go in each datagram; the address may be unicast or multicast.

## Run

From the repository root:

```sh
go run ./example/rtsp-to-udp -to 239.0.0.1:1234 rtsp://192.168.1.10/stream
ffplay udp://@239.0.0.1:1234
```

## Flags

```
usage: rtsp-to-udp [-to host:port] rtsp://...
  -to string
    	UDP destination host:port (unicast or multicast) (default "127.0.0.1:1234")
```

## Example

```sh
go run ./example/rtsp-to-udp -to 239.0.0.1:1234 rtsp://192.168.1.10/stream
```

Output:

```
2026/12/06 22:20:45 sending MPEG-TS to udp://239.0.0.1:1234
```

Play it with `ffplay udp://@239.0.0.1:1234` or VLC (`udp://@239.0.0.1:1234`).

## Test

```sh
go test ./example/rtsp-to-udp
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
