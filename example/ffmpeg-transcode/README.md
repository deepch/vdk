# ffmpeg-transcode

`ffmpeg-transcode` re-encodes a stream with the ffmpeg command line while vdk does the input and output: vdk reads the source (file, rtsp://, rtmp://, dvrip://), pipes it to ffmpeg as live Matroska, reads ffmpeg's Matroska output back as packets and writes them to any vdk output (file or rtmp://). No cgo is needed, and Matroska carries every codec vdk knows, so G.711 camera audio can become AAC for browsers or YouTube, H.265 can become H.264 for browsers, or a 4K stream a small preview.

## Run

From the repository root:

```sh
go run ./example/ffmpeg-transcode -acodec aac rtsp://cam/stream rtmp://localhost/live/cam
go run ./example/ffmpeg-transcode -vcodec libx264 -width 640 -vb 800k big.mkv small.mp4
```

## Flags

```
usage: ffmpeg-transcode [-vcodec copy] [-acodec copy] [-width 0] [-vb ''] input output
  -acodec string
    	audio: copy, aac, libopus, pcm_alaw, ... or none (default "copy")
  -preset string
    	x264/x265 preset (default "veryfast")
  -vb string
    	video bitrate, e.g. 1M
  -vcodec string
    	video: copy, libx264, libx265, ... or none (default "copy")
  -width int
    	scale video to this width (needs a video encoder)
```

## Example

```sh
go run ./example/ffmpeg-transcode -vcodec libx264 -width 640 -vb 800k clip.mp4 small.mp4
```

Output:

```
2026/12/06 22:19:27 output track 0: H264
2026/12/06 22:19:27 output track 1: AAC
2026/12/06 22:19:27 wrote 719 packets in 128ms
```

Needs the `ffmpeg` command line in `PATH`.

## Test

```sh
go test ./example/ffmpeg-transcode
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
