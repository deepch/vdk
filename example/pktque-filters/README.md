# pktque-filters

`pktque-filters` runs packets through the filters of av/pktque, wrapped around a demuxer with pktque.FilterDemuxer, and prints each packet's time before and after:

- WaitKeyFrame drops everything before the first video key frame,
- FixTime makes time start at zero and stay monotonic,
- CalcDuration fills in Duration from the gap to the previous packet,
- Walltime delivers packets at their own pace (like ffmpeg -re),
- dropAudio is a custom filter: any type with ModifyPacket is one.

## Run

From the repository root:

```sh
go run ./example/pktque-filters -n 20 -wait -zero -dur clip.ts
```

## Flags

```
usage: pktque-filters [-n 20] [-wait] [-zero] [-dur] [-re] [-an] file-or-url
  -an
    	custom filter: drop audio
  -dur
    	CalcDuration: fill in packet durations (default true)
  -n int
    	packets to print (default 20)
  -re
    	Walltime: deliver packets in real time
  -wait
    	WaitKeyFrame: start at the first video key frame (default true)
  -zero
    	FixTime: start time at 0 and keep it increasing (default true)
```

## Example

```sh
go run ./example/pktque-filters -n 6 -wait -zero -dur clip.ts
```

Output:

```
track    key         in        out   duration
0:H264   K        1.421      0.000      0.000
0:H264            1.461      0.040      0.040
0:H264            1.501      0.080      0.040
0:H264            1.541      0.120      0.040
0:H264            1.581      0.160      0.040
0:H264            1.621      0.200      0.040
dropped 0 packets, took 0s
```

## Test

```sh
go test ./example/pktque-filters
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
