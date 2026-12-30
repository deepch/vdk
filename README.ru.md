# vdk — Video Development Kit

[English](README.md) · **Русский** · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

Библиотека Go для передачи и записи видео. Клиент читает потоки, а мультиплексор записывает пакеты в файл или отправляет их в браузер. Для основных пакетов достаточно Go.

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## Установка в модуле приложения

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## Локальная проверка

Из корня репозитория запустите пример и тесты. Камера не нужна. Ожидается AAC LC, 48 кГц, стерео.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## Поток RTSP

Сначала опубликуйте поток на локальном сервере по адресу ниже. Команда выводит дорожки, частоту кадров, битрейт и длину GOP. При ошибке проверьте порт и путь. Для RTP по UDP добавьте `-udp`.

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

## Выбор API

Для новых проектов используйте `format/rtsp` и `format/webrtcv4`. В таблице приведены статусы для master. Сверяйте API с тегом установленной версии.

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| Рекомендуемые | `format/rtsp`, `format/webrtcv4` |
| Стабильные | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| Новые | `format/whip`, `format/whep`, `format/srt` |
| Устаревшие | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

Для `cgo/ffmpeg` нужны компилятор C, pkg-config и заголовки FFmpeg 4.0 или новее. Если не найден libavcodec, проверьте установку пакетов для разработки.

## Примеры и документация

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
