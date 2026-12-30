# vdk — Video Development Kit

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · **Deutsch** · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

Go-Bibliothek für Videoübertragung und Aufzeichnung. Der Client liest den Stream, der Muxer schreibt die Pakete in eine Datei oder sendet sie an den Browser. Die Kernpakete benötigen nur Go.

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## Installation im Anwendungsmodul

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## Lokaler Test

Beispiel und Tests im Stammverzeichnis des Repositorys starten. Auch ohne Kamera ergibt sich AAC LC mit 48 kHz und zwei Kanälen.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## RTSP-Stream

Zuerst den Stream unter der folgenden URL auf einem lokalen Server bereitstellen. Der Befehl zeigt Spuren, Bildrate, Bitrate und GOP-Länge. Bei Verbindungsfehlern Port und Pfad prüfen. Mit `-udp` fordert der Client RTP über UDP an.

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

## API-Auswahl

Für neue Projekte empfehlen wir `format/rtsp` und `format/webrtcv4`. Die Tabelle beschreibt master. Die API anhand des installierten Tags prüfen.

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| Empfohlen | `format/rtsp`, `format/webrtcv4` |
| Stabil | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| Neu | `format/whip`, `format/whep`, `format/srt` |
| Veraltet | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

Für `cgo/ffmpeg` sind ein C-Compiler, pkg-config und die Header von FFmpeg ab Version 4.0 nötig. Bei fehlendem libavcodec die Entwicklungspakete prüfen.

## Beispiele und Dokumentation

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
