# vdk — Video Development Kit

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · **Português (Brasil)** · [Deutsch](README.de.md) · [Français](README.fr.md)

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

Biblioteca Go para transmitir e gravar vídeo. O cliente lê o fluxo e o multiplexador grava os pacotes em arquivo ou os envia ao navegador. Os pacotes principais só precisam de Go.

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## Instalação no módulo da aplicação

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## Teste local

Execute o exemplo e os testes na raiz do repositório. Sem câmera, você verá AAC LC, 48 kHz e dois canais.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## Fluxo RTSP

Primeiro publique o fluxo em um servidor local no endereço abaixo. O comando mostra faixas, quadros por segundo, taxa de bits e tamanho do GOP. Em caso de falha, confira a porta e o caminho. Adicione `-udp` para solicitar RTP via UDP.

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

## Escolha da API

Para projetos novos use `format/rtsp` e `format/webrtcv4`. A tabela descreve master. Confira a API na tag da versão instalada.

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| Recomendados | `format/rtsp`, `format/webrtcv4` |
| Estáveis | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| Novos | `format/whip`, `format/whep`, `format/srt` |
| Legados | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

O pacote `cgo/ffmpeg` requer um compilador C, pkg-config e cabeçalhos do FFmpeg 4.0 ou posterior. Se faltar libavcodec, verifique os pacotes de desenvolvimento.

## Exemplos e documentação

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
