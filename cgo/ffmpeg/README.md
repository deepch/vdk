# cgo/ffmpeg

Optional cgo bindings to FFmpeg's libavcodec and libswresample:

- `VideoDecoder`: H.264 to `image.YCbCr` pictures (`Decode`, and
  `DecodeSingle` for a single key frame such as a snapshot).
- `AudioDecoder`: AAC, G.711 A-law and µ-law, Speex to raw `av.AudioFrame`.
- `AudioEncoder`: AAC (`NewAudioEncoderByCodecType(av.AAC)`) or any FFmpeg
  audio encoder by name (`NewAudioEncoderByName`); frames of another format
  are resampled first.
- `Resampler`: sample format, channel layout and sample rate conversion.
- `AudioCodecHandler`: registers the decoder and encoder for `av/avutil`
  and `av/transcode`.

The rest of vdk is pure Go and never imports this package.

## Requirements

cgo (a C compiler), pkg-config and the development packages of FFmpeg 4.0
or newer: libavcodec, libavutil and libswresample. libavformat,
libswscale and libavresample (removed in FFmpeg 5) are not used.

```sh
# Debian, Ubuntu
sudo apt install gcc pkg-config libavcodec-dev libavutil-dev libswresample-dev
# Fedora (FFmpeg from RPM Fusion)
sudo dnf install gcc pkgconf ffmpeg-devel
# Alpine
apk add gcc musl-dev pkgconf ffmpeg-dev
# macOS
brew install pkg-config ffmpeg
```

FFmpeg in another prefix (built from source, Windows MSYS2) is found
through `PKG_CONFIG_PATH`:

```sh
PKG_CONFIG_PATH=/opt/ffmpeg/lib/pkgconfig go build ./...
```

Without the packages the build stops with one of:

```
fatal error: libavcodec/avcodec.h: No such file or directory
Package libavcodec was not found in the pkg-config search path.
```

With `CGO_ENABLED=0` the package does not build at all ("build constraints
exclude all Go files"): leave it out of pure-Go builds.

## Tests

CI runs the tests with FFmpeg 4.4, 5.1, 6.1 and 7.1 (Ubuntu and Debian
packages) and the current Homebrew FFmpeg (9.1 at the time of writing):

```sh
go test -race ./cgo/ffmpeg
go test -race -tags ffmpeg ./example/ffmpeg-decode-jpeg ./example/ffmpeg-audio-transcode
```

## Examples

- [ffmpeg-decode-jpeg](../../example/ffmpeg-decode-jpeg): decode video and
  save JPEG pictures.
- [ffmpeg-audio-transcode](../../example/ffmpeg-audio-transcode): G.711 to
  AAC with `av/transcode` while video is copied.
