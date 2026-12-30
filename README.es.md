# vdk — Video Development Kit

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · **Español** · [Português (Brasil)](README.pt-BR.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

Biblioteca de Go para transmitir y grabar vídeo. El cliente lee el flujo y el multiplexor escribe los paquetes en un archivo o los envía al navegador. Los paquetes principales solo requieren Go.

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## Instalación en el módulo de la aplicación

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## Prueba local

Ejecuta el ejemplo y las pruebas desde la raíz del repositorio. Sin cámara, obtendrás AAC LC, 48 kHz y dos canales.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## Flujo RTSP

Publica primero en un servidor local con la URL indicada. Verás pistas, fotogramas por segundo, tasa de bits y longitud del GOP. Si falla la conexión, comprueba el puerto y la ruta. Añade `-udp` para solicitar RTP por UDP.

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

## Selección de API

Para proyectos nuevos usa `format/rtsp` y `format/webrtcv4`. La tabla describe master. Comprueba la API en la etiqueta de tu versión.

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| Recomendados | `format/rtsp`, `format/webrtcv4` |
| Estables | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| Nuevos | `format/whip`, `format/whep`, `format/srt` |
| Antiguos | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

Para `cgo/ffmpeg` necesitas un compilador de C, pkg-config y las cabeceras de FFmpeg 4.0 o posterior. Si falta libavcodec, revisa los paquetes de desarrollo.

## Ejemplos y documentación

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
