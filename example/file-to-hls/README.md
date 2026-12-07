# file-to-hls

`file-to-hls` packages a media file as video-on-demand HLS with MPEG-TS segments: an index.m3u8 playlist and seg-000.ts, seg-001.ts ... Segments end at key frames after -segment. Copy the directory to any web server (or use -serve) and play it with Safari, hls.js, VLC or a TV.

For live streams use format/hls instead (see rtsp-to-hls).

## Run

From the repository root:

```sh
go run ./example/file-to-hls -segment 6s -o vod clip.mp4
go run ./example/file-to-hls -o vod -serve :8080 clip.mp4   # then open http://localhost:8080/index.m3u8
```

## Flags

```
usage: file-to-hls [-o hls] [-segment 6s] [-serve :8080] input
  -o string
    	output directory (default "hls")
  -segment duration
    	minimum segment length (default 6s)
  -serve string
    	serve the directory on this HTTP address when done
```

## Example

```sh
go run ./example/file-to-hls -segment 4s -o vod clip.mp4
```

Output:

```
2026/12/06 22:18:36 wrote vod/index.m3u8 with 3 segments
```

vod/index.m3u8:

```
#EXTM3U
#EXT-X-VERSION:3
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-TARGETDURATION:4
#EXT-X-MEDIA-SEQUENCE:0
#EXTINF:4.000,
seg-000.ts
#EXTINF:4.000,
seg-001.ts
#EXTINF:2.000,
seg-002.ts
#EXT-X-ENDLIST
```

## Test

```sh
go test ./example/file-to-hls
```

The test runs the example against a local file or a fake source (see [internal/testmedia](../internal/testmedia)), no camera needed.

[All examples](../README.md)
