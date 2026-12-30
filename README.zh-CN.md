# vdk — Video Development Kit

[English](README.md) · [Русский](README.ru.md) · **简体中文** · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

用于视频传输和录制的 Go 库。客户端读取流，封装器将数据包写入文件或发送到浏览器。核心包只需要 Go。

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## 在应用模块中安装

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## 本地验证

从仓库根目录运行示例和测试。无需摄像头。预期结果为 AAC LC、48 kHz、双声道。

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## RTSP 流

先在本地服务器上向下方地址发布流。命令会显示轨道、帧率、码率和 GOP 长度。连接失败时请检查端口和路径。添加 `-udp` 可请求通过 UDP 传输 RTP。

```sh
go run ./example/rtsp-info -n 250 -timeout 10s rtsp://127.0.0.1:8554/cam
```

```go
c, err := rtsp.DialTimeout("rtsp://127.0.0.1:8554/cam", 5*time.Second)
if err != nil {
	return err
}
defer c.Close()
c.RtspTimeout = 10 * time.Second

streams, err := c.Streams() // OPTIONS, DESCRIBE, SETUP, PLAY; waits for SPS/PPS
if err != nil {
	return err
}
for {
	pkt, err := c.ReadPacket() // one whole frame: H.264/H.265 access unit in AVCC
	if err != nil {
		return err
	}
	fmt.Println(streams[pkt.Idx].Type(), pkt.Time, pkt.IsKeyFrame, len(pkt.Data))
}
```

## 选择 API

新项目推荐使用 `format/rtsp` 和 `format/webrtcv4`。下表反映 master 的状态。请按已安装的版本标签核对 API。

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| 推荐 | `format/rtsp`, `format/webrtcv4` |
| 稳定 | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| 新增 | `format/whip`, `format/whep`, `format/srt` |
| 旧版 | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

使用 `cgo/ffmpeg` 需要 C 编译器、pkg-config 和 FFmpeg 4.0 或更高版本的头文件。找不到 libavcodec 时请检查开发包。

## 示例与文档

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
