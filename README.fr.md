# vdk — Video Development Kit

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Português (Brasil)](README.pt-BR.md) · [Deutsch](README.de.md) · **Français**

[![Go 1.26.0](https://img.shields.io/badge/Go-1.26.0-007d9c)](go.mod)
[![Go Reference](https://pkg.go.dev/badge/github.com/deepch/vdk.svg)](https://pkg.go.dev/github.com/deepch/vdk)
[v0.0.36](https://github.com/deepch/vdk/releases/tag/v0.0.36) · [MIT](LICENSE)

Bibliothèque Go pour diffuser et enregistrer de la vidéo. Le client lit le flux et le multiplexeur écrit les paquets dans un fichier ou les envoie au navigateur. Les paquets de base nécessitent uniquement Go.

RTSP · RTMP · SRT · DVRIP · WebRTC · WHIP/WHEP · HLS / LL-HLS
H.264 · H.265 · AAC · Opus · G.711 · MP4 · fMP4 · MKV · MPEG-TS · FLV

## Installation dans le module de l’application

Go 1.26.0+

```sh
go get github.com/deepch/vdk@v0.0.36
```

## Test local

Lancez l’exemple et les tests à la racine du dépôt. Sans caméra, vous obtiendrez AAC LC, 48 kHz et deux canaux.

```sh
go run ./example/aac-config -config 1190
go test ./example/aac-config ./example/rtsp-info
```

## Flux RTSP

Publiez d’abord le flux sur un serveur local à l’adresse indiquée. La commande affiche les pistes, la cadence, le débit et la longueur du GOP. En cas d’échec, vérifiez le port et le chemin. Ajoutez `-udp` pour demander RTP sur UDP.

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

## Choix de l’API

Pour un nouveau projet, utilisez `format/rtsp` et `format/webrtcv4`. Le tableau décrit master. Vérifiez l’API dans la version installée.

| [API](README.md#packages) | [master](https://github.com/deepch/vdk/tree/master) |
|---|---|
| Recommandés | `format/rtsp`, `format/webrtcv4` |
| Stables | `av`, `av/relay`, `av/pubsub`, `format/mp4`, `format/mkv`, `format/hls`, `format/rtmp` |
| Nouveaux | `format/whip`, `format/whep`, `format/srt` |
| Anciens | `format/rtspv2`, `format/webrtc`, `format/webrtcv3` |

Pour `cgo/ffmpeg`, il faut un compilateur C, pkg-config et les en-têtes de FFmpeg 4.0 ou ultérieur. Si libavcodec est introuvable, vérifiez les paquets de développement.

## Exemples et documentation

- [AAC](example/aac-config) · [RTSP → MP4](example/rtsp-to-mp4) · [DVRIP → MKV](example/dvrip-to-mkv) · [RTSP → WebRTC](example/rtsp-to-webrtc)
- [`av.Packet` → `av.Muxer`](docs/architecture.md) · [FFmpeg](README.md#the-optional-ffmpeg-bindings) · [API v0.0.36](https://pkg.go.dev/github.com/deepch/vdk@v0.0.36/av)
- [RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [RTSPtoWeb + Docker](https://github.com/deepch/RTSPtoWeb) · [SRTtoWebRTC](https://github.com/deepch/SRTtoWebRTC)
