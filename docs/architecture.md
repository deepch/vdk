# vdk architecture

How the packages fit together and how the live path (RTSP in, WebRTC out)
works inside. The [README](../README.md) has the package map and
examples; [pkg.go.dev](https://pkg.go.dev/github.com/deepch/vdk) has the
API reference.

- [Core model](#core-model)
- [Time](#time)
- [Layers](#layers)
- [format/rtsp: the RTSP client](#formatrtsp-the-rtsp-client)
- [av/pubsub: one writer, many readers](#avpubsub-one-writer-many-readers)
- [av/relay: a stream table for camera servers](#avrelay-a-stream-table-for-camera-servers)
- [format/fmp4: fragmented MP4](#formatfmp4-fragmented-mp4)
- [format/hls: live HLS and LL-HLS](#formathls-live-hls-and-ll-hls)
- [format/webrtcv4: the WebRTC muxer](#formatwebrtcv4-the-webrtc-muxer)
- [Codec parsers](#codec-parsers)
- [Registry: avutil.Open and Create](#registry-avutilopen-and-create)
- [Concurrency rules](#concurrency-rules)
- [Writing a new format](#writing-a-new-format)

## Core model

Every format speaks the same small vocabulary, defined in package `av`:

```mermaid
classDiagram
    direction LR
    class CodecData {
        <<interface>>
        Type() CodecType
    }
    class VideoCodecData {
        <<interface>>
        Width() int
        Height() int
    }
    class AudioCodecData {
        <<interface>>
        SampleRate() int
        ChannelLayout() ChannelLayout
        SampleFormat() SampleFormat
        PacketDuration(data) Duration
    }
    class Packet {
        IsKeyFrame bool
        Idx int8
        Time Duration
        CompositionTime Duration
        Duration Duration
        Data []byte
    }
    class Demuxer {
        <<interface>>
        Streams() []CodecData
        ReadPacket() Packet
    }
    class Muxer {
        <<interface>>
        WriteHeader([]CodecData)
        WritePacket(Packet)
        WriteTrailer()
    }
    CodecData <|-- VideoCodecData
    CodecData <|-- AudioCodecData
    VideoCodecData <|.. h264parser_CodecData
    VideoCodecData <|.. h265parser_CodecData
    AudioCodecData <|.. aacparser_CodecData
    Demuxer ..> CodecData : describes tracks
    Demuxer ..> Packet : produces
    Muxer ..> Packet : consumes
```

- **`CodecData`** is everything a decoder needs before the first frame: SPS
  and PPS (H.264), VPS, SPS and PPS (H.265), the AudioSpecificConfig
  (AAC), sample rate and channels. `Streams()` returns one per track; the
  slice index is the track number.
- **`Packet`** is one compressed frame of track `Idx`. Video is one whole
  access unit (every slice of a picture) in **AVCC** form: each NAL unit
  prefixed by its 4-byte big-endian length. `IsKeyFrame` marks a picture
  a decoder can start from (IDR for H.264, IRAP for H.265).
- **`Demuxer`** and **`Muxer`** move packets. `WriteHeader` is called once
  with the tracks, then `WritePacket` for each packet, then `WriteTrailer`
  (which matters for files: MP4 writes its index there).

Because every format agrees on this, a pipeline is just a loop:

```go
streams, _ := src.Streams()
dst.WriteHeader(streams)
for {
	pkt, err := src.ReadPacket()
	if err != nil {
		break
	}
	dst.WritePacket(pkt)
}
dst.WriteTrailer()
```

`avutil.CopyFile` is that loop.

## Time

```mermaid
flowchart LR
    rtp["RTP timestamp<br/>32-bit, 90 kHz video,<br/>8/48 kHz audio"] -->|"unwrap, rebase to<br/>first packet"| t["Packet.Time<br/>time.Duration"]
    pes["PES PTS/DTS<br/>33-bit, 90 kHz"] --> t
    t -->|"WebRTC: ticks of the<br/>track clock"| rtpout["outgoing RTP<br/>timestamp"]
    t -->|"MP4/fMP4: track<br/>timescale"| mp4["sample times"]
```

- `Packet.Time` is a `time.Duration` since the start of the track. Sources
  convert their clocks into it; sinks convert it back into theirs.
- `CompositionTime` is PTS minus DTS for streams with B-frames; `Time` is
  then the decode time. The RTSP client reports presentation time (RTP
  timestamps are presentation times), so with B-frames its `Time` steps
  back a little; WebRTC needs exactly that.
- Conversions split seconds from the remainder before multiplying, so
  sessions of days or weeks do not overflow `int64` nanoseconds. 32-bit
  RTP timestamps are unwrapped.
- Each RTSP track starts at 0 on its own first packet. Tracks are not yet
  aligned by RTCP sender reports, so A/V sync relies on the camera
  starting both at once (which cameras do).

## Layers

```mermaid
flowchart TB
    subgraph app["Your program"]
        prog["RTSPtoWebRTC, RTSPtoWeb, ..."]
    end
    subgraph protocols["format/"]
        direction LR
        rtsp["rtsp"] ~~~ rtmp["rtmp"] ~~~ webrtc["webrtcv4"]
        mp4["mp4"] ~~~ fmp4["fmp4"] ~~~ ts["ts"] ~~~ flv["flv"] ~~~ mkv["mkv"]
    end
    subgraph plumbing["av/"]
        direction LR
        avutil["avutil<br/>registry, copy"] ~~~ relay["relay<br/>streams"] ~~~ pubsub["pubsub<br/>fan-out"] ~~~ pktque["pktque<br/>filters"]
    end
    subgraph codecs["codec/"]
        direction LR
        h264["h264parser"] ~~~ h265["h265parser"] ~~~ aac["aacparser"] ~~~ opus["opusparser"]
    end
    subgraph base["foundation"]
        direction LR
        av["av<br/>types"] ~~~ bits["utils/bits<br/>bit readers, BE helpers"]
    end
    app --> protocols --> codecs --> base
    app --> plumbing --> base
    protocols --> plumbing
```

Dependencies point down only: codecs know nothing about containers,
containers nothing about each other. The only cgo is in `cgo/ffmpeg`
(and `av/transcode`, which uses it); nothing else imports them.

## format/rtsp: the RTSP client

### Session

```mermaid
sequenceDiagram
    autonumber
    participant C as rtsp.Client
    participant S as Camera
    C->>S: OPTIONS
    S-->>C: 200 (or 401: retry with Basic or Digest auth)
    C->>S: DESCRIBE (Accept: application/sdp)
    S-->>C: SDP: tracks, payload types, sprop parameter sets
    loop every supported track
        C->>S: SETUP RTP/AVP/TCP#59;interleaved=2n-(2n+1)
        alt 461 Unsupported Transport (first track)
            C->>C: open even/odd UDP port pairs
            C->>S: SETUP RTP/AVP#59;unicast#59;client_port=p-(p+1)
        end
        S-->>C: 200, Session
    end
    C->>S: PLAY
    loop media
        S-->>C: RTP ($-framed on TCP, or UDP datagrams)
        C->>S: OPTIONS keep-alive (RtpKeepAliveTimeout, 25 s on UDP)
    end
```

`Streams()` runs the session up to the point where every track has codec
data: from the SDP (`sprop-parameter-sets`, AAC `config`) or, if the SDP
lacks them, from the first in-band SPS and PPS. It is driven by a small
stage machine:

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Options
    Options --> Describe
    Describe --> Setup
    Setup --> Play
    Play --> WaitCodecData: SPS/PPS not in SDP
    Play --> Ready: all codec data known
    WaitCodecData --> Ready: in-band SPS/PPS read
    Ready --> [*]
```

Calling `ReadPacket` first runs the same stages. `Setup`, `Play` and the
others can also be called one by one for custom flows.

Transport details:

- **TCP interleaved** is the default: RTP and RTCP arrive on the RTSP
  connection framed by `$`, channel and length.
- **UDP** is used when the server answers `461`, or from the start with
  `Client.TransportUDP`. Packets are accepted only from the server's IP;
  the client sends a small packet to each server port first to open NAT
  mappings. RTSP replies are read in the background so the server's
  keep-alive answers do not pile up.
- **RTSPS** (`rtsps://`, default port 322) wraps the connection in TLS.
  `DialTimeout` verifies the certificate; `DialTLSTimeout` takes a
  `*tls.Config`.
- **Authentication**: Basic and Digest, from the URL's user info.

### From RTP packets to frames

```mermaid
flowchart TD
    rtp["RTP packet<br/>header: marker, timestamp"] --> pt{"payload"}
    pt -- "H.264 single NAL 1-23" --> au
    pt -- "H.264 STAP-A 24 /<br/>H.265 AP 48" --> split["split aggregated NAL units"] --> au
    pt -- "H.264 FU-A 28 /<br/>H.265 FU 49" --> fu["reassemble fragments<br/>(dropped if the start was lost)"] --> au
    pt -- "SPS/PPS/VPS" --> params["update codec data;<br/>signal ErrCodecDataChange"]
    pt -- "MPEG-TS, payload 33" --> ts["format/ts push demuxer"] --> au
    pt -- "AAC, G.711, Opus" --> frame
    au["access unit<br/>all NAL units of one timestamp"] -->|"marker bit, or<br/>timestamp changed"| frame["av.Packet<br/>AVCC, IsKeyFrame, Time"]
```

- Slices are collected per RTP timestamp. The unit is emitted on the
  marker bit, or when the next timestamp starts (if the marker packet was
  lost). One `Packet` is therefore one picture, which is what decoders,
  MP4 samples and WebRTC frames want.
- `IsKeyFrame` is set for H.264 IDR (type 5) and H.265 IRAP (types
  16–21). SEI, AUD and other non-slice units are skipped.
- Payloads are length-checked; malformed packets return an error (or are
  skipped with `SkipErrRtpBlock`) instead of panicking.
- **MPEG-TS over RTP** (static payload type 33, RFC 2250): the payload
  goes through the `format/ts` demuxer in push mode, and its H.264 video
  becomes the track. Other elementary streams are dropped.

### Codec changes

For H.264 over RTP, changing either SPS or PPS can change the codec
configuration. When the new pair is usable, `ReadPacket` returns
`ErrCodecDataChange` before the first picture using it. Continue with
the client returned by `HandleCodecDataChange()` to get the new codec
data and read that queued picture, even when it arrived in the same
STAP-A as the parameter sets. While other tracks are still being
probed, the reader keeps each picture with its timing and codec
configuration. It reports changes in delivery order after discovery.

For H.264 RTP the reader checks parameter-set lengths and NAL types,
parses the SPS and checks the PPS ID, its SPS reference, the two flags
following the IDs and the slice-group count. It does not validate the
rest of the PPS or match slice headers to PPS IDs.

Muxers that can take new parameter sets
(`webrtcv4.UpdateCodec`) carry on; files usually start a new segment.

## av/pubsub: one writer, many readers

```mermaid
flowchart LR
    w["writer<br/>WritePacket never waits"] --> buf

    subgraph buf["Queue buffer (pktque.Buf)"]
        direction LR
        k1["K"] --- p1["P"] --- p2["P"] --- p3["P"] --- k2["K"] --- p4["P"] --- p5["P"]
    end

    o["Oldest()<br/>cached GOP"] -.-> k1
    l["Latest()<br/>next packet"] -.-> p5
    d["DelayedGopCount(1)<br/>DelayedTime(2s)"] -.-> k2
```

- The buffer starts at a key frame as soon as the stream has video, and
  keeps `MaxGopCount` complete GOPs (2 by default; `SetMaxGopCount(1)` for
  live viewing). A GOP longer than `MaxPackets` (4096) is cut.
- A cursor is a read position. It never consumes: any number of cursors
  read the same packets, each from one goroutine.
- A cursor that falls so far behind that its position was dropped jumps
  to the newest key frame, so a slow reader loses packets but never sees
  a broken picture, and never slows the writer.
- `WriteHeader` again replaces the codecs (camera reconnected with a new
  resolution); cursors notice and wait for the next key frame.
- `Close` makes every pending and future `ReadPacket` return `io.EOF`.

## av/relay: a stream table for camera servers

`av/relay` is what the RTSPto* servers share: a `Hub` of named streams,
each with at most one camera session, fanned out to any number of
viewers through an `av/pubsub` queue.

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Idle: Add (on-demand)
    [*] --> Connecting: Add (always-on)
    Idle --> Connecting: first Codecs / Subscribe
    Connecting --> Running: codecs ready
    Connecting --> Retry: dial error
    Running --> Retry: error, EOF,<br/>no packets for PacketTimeout
    Retry --> Connecting: after RetryDelay
    Running --> Idle: on-demand,<br/>no viewers for IdleTimeout
```

```go
hub := relay.NewHub(ctx, relay.Options{})
hub.Add("garage", relay.Config{URL: "rtsp://...", OnDemand: true})

st, _ := hub.Get("garage")
codecs, err := st.Codecs(ctx) // starts the session, waits for SPS/PPS
v := st.Subscribe()
defer v.Close()
for pkt := range v.Packets() {
    // whole frames; the first one is a key frame
}
```

- `Codecs` waits (up to `CodecTimeout`) until the video codec has its
  parameter sets, so a muxer can be built at once.
- An always-on stream keeps the last GOP, so a new viewer gets a picture
  immediately; on-demand streams start at the next key frame.
- When the camera reconnects with different codecs, `Viewer.Codecs`
  returns a new generation number; the application rebuilds its muxer
  (a new init segment, a new SDP).
- `Options.Dial` replaces the RTSP source, which is how the tests run
  without a camera.

## format/fmp4: fragmented MP4

`NewMovie(codecs)` builds one init segment (`ftyp` + `moov`) for all
tracks; `WritePacket` queues packets and `Fragment()` turns everything
but the last queued packet into a `moof` + `mdat` (the last one is kept
to know the previous sample's duration). Cut fragments at key frames for
MSE and HLS segments, or every ~200 ms for LL-HLS parts.

| Codec | Sample entry | Time scale |
|---|---|---|
| H.264 | `avc1` + `avcC` | 90000 |
| H.265 | `hvc1` + `hvcC` | 90000 |
| AAC | `mp4a` + `esds` | sample rate |
| Opus | `Opus` + `dOps` | 48000 |

`CodecData.Tag()` gives the RFC 6381 string for `MediaSource.isTypeSupported`
and HLS `CODECS`, e.g. `avc1.42C01F`, `hvc1.1.6.L93.B0`, `mp4a.40.2`.

## format/hls: live HLS and LL-HLS

`hls.Muxer` turns the packets of one live stream into HLS with fMP4
segments and serves it: it is an `http.Handler` for `index.m3u8`,
`init.mp4`, `seg/{msn}.m4s` and `part/{msn}.{n}.m4s`.

```mermaid
flowchart LR
    pkt["WritePacket"] --> key{"video key frame and<br/>segment ≥ SegmentDuration?"}
    key -- "yes" --> seg["close part and segment,<br/>open the next one"]
    key -- "no" --> part{"PartDuration set and the<br/>next frame would overflow the part?"}
    part -- "yes" --> p["close part"]
    part -- "no" --> q["queue"]
    seg & p --> wake["wake blocked requests"]
```

```go
m, err := hls.NewMuxer(codecs, hls.Options{
    SegmentDuration: 2 * time.Second,        // minimum; cut at the next key frame
    PartDuration:    200 * time.Millisecond, // 0 for plain HLS
})
http.Handle("/cam/", http.StripPrefix("/cam/", m))
for pkt := range packets {
    m.WritePacket(pkt)
}
m.Close()
```

- Every segment starts with a key frame (`EXT-X-INDEPENDENT-SEGMENTS`);
  its length is the first GOP boundary after `SegmentDuration`. Set
  `SegmentDuration` to at least the camera's GOP so
  `EXT-X-TARGETDURATION` does not have to grow.
- With `PartDuration`, parts are cut on frame boundaries and never exceed
  it; `_HLS_msn`/`_HLS_part` requests and the `PRELOAD-HINT` part block
  until that media exists (at most three target durations).
- The playlist keeps `Segments` complete segments; two more stay
  downloadable for slow clients.
- One video track and at most one audio track; codecs as in
  `format/fmp4`. Timestamps start at the first key frame.

## format/rtmp and format/flv: publishing

`rtmp.Dial` connects to an RTMP server (`rtmp://`, or `rtmps://` over
TLS, port 443 by default); `WriteHeader` and `WritePacket` publish, as
for any muxer. The same FLV tags go into files with `flv.NewMuxer`.

```mermaid
flowchart LR
    pkt["av.Packet<br/>Annex B or length-prefixed"] --> lp["length-prefixed NAL units"]
    lp --> tag{"codec"}
    tag -- "H.264" --> avc["legacy video tag<br/>codec id 7"]
    tag -- "H.265" --> ex["Enhanced RTMP tag<br/>FourCC hvc1"]
    tag -- "AAC" --> aac["audio tag"]
    avc & ex & aac --> chunk["RTMP chunks / FLV file"]
```

- H.265 uses [Enhanced RTMP](https://github.com/veovera/enhanced-rtmp):
  the video tag header has the `0x80` flag, a packet type and the FourCC
  `hvc1`; `onMetaData` carries the FourCC as `videocodecid`, and the
  `connect` command lists `hvc1` in `fourCcList`. This is what YouTube,
  ffmpeg 6.1+ and OBS 30+ use. `flv.LegacyHEVC = true` switches back to
  the non-standard codec id 12 for servers that only know that.
- The demuxer reads both forms, and skips the empty sequence headers
  ffmpeg writes before the real ones.
- Video frames may be Annex B (as the RTSP client delivers H.265); they
  are converted to length-prefixed NAL units.

## format/webrtcv4: the WebRTC muxer

One `Muxer` is one browser peer, built on
[pion/webrtc v4](https://github.com/pion/webrtc).

```mermaid
sequenceDiagram
    autonumber
    participant App
    participant M as webrtcv4.Muxer
    participant P as pion PeerConnection
    participant B as Browser
    App->>M: NewMuxer(Options)
    App->>M: Answer(ctx, codecs, offer)
    M->>P: tracks for H.264/H.265/Opus/G.711<br/>(H.265 only if offered)
    M->>P: SetRemoteDescription, CreateAnswer
    M->>M: wait for candidates, max GatherTimeout (1 s)
    M-->>App: answer SDP
    App-->>B: answer
    B->>P: ICE, DTLS
    P-->>M: connected
    M-->>App: Connected() closed
    loop App writes
        App->>M: WritePacket(pkt)
        M->>M: wait for first key frame,<br/>add SPS/PPS, drop AUD,<br/>Time to RTP clock
        M->>B: SRTP
    end
    B-->>M: RTCP PLI / FIR
    M-->>App: OnKeyFrameRequest()
    B--xM: closes or 30 s without connecting
    M-->>App: Done() closed, Err()
```

Behaviour worth knowing:

- **Fast answer.** Host candidates are ready at once; STUN results are
  waited for at most `GatherTimeout`. With `OnICECandidate` and a negative
  timeout it does trickle ICE.
- **Nothing before connected.** Packets written before ICE and DTLS
  complete are dropped, then video starts at the first key frame and
  audio waits for it. Feed a viewer after `Connected()` fires, from a
  cached key frame, for an instant picture.
- **Timing from the source.** RTP timestamps are computed from
  `Packet.Time`, not from a fixed frame rate, so variable frame rates and
  A/V sync follow the camera.
- **Key frames are self-contained.** Parameter sets are prepended to a key
  frame that lacks them, so a decoder can always start there.
- **H.265** is added only if the browser's offer lists it (Chrome/Edge
  with hardware decoding, Safari); otherwise that track is skipped and the
  rest of the stream still plays.
- **One port for all peers.** `Options.Configure` runs last on pion's
  `SettingEngine`, e.g. to set a shared `ice.UDPMux` and ICE-TCP mux.
- **Supported**: H.264, H.265, Opus, PCMA and PCMU (8 kHz mono). `Supported(c)`
  tells which tracks will be sent; AAC and MJPEG need transcoding.

## Codec parsers

| Package | Parses | Builds |
|---|---|---|
| `h264parser` | SPS (size, profile, frame rate), Annex B and AVCC NAL streams, AVCDecoderConfigurationRecord | `CodecData` from SPS+PPS or a record |
| `h265parser` | VPS/SPS/PPS, NAL types, HEVCDecoderConfigurationRecord | `CodecData` from VPS+SPS+PPS or a record |
| `aacparser` | AudioSpecificConfig, ADTS headers | `CodecData`, ADTS headers for TS |
| `opusparser` | TOC byte: frame count and duration per packet | `CodecData` |
| `codec` | — | PCMA, PCMU, PCM, Opus and Speex `CodecData` |

`SplitNALUs` accepts both Annex B (start codes) and AVCC (length
prefixes) and reports which it found, so callers do not have to guess.

## Registry: avutil.Open and Create

```mermaid
flowchart LR
    url["avutil.Open(url)"] --> h{"handlers in order"}
    h -->|"rtsp://"| rtsp["rtsp.Dial"]
    h -->|"rtmp://"| rtmp["rtmp.Dial"]
    h -->|".mp4, probe box type"| mp4["mp4.NewDemuxer"]
    h -->|".ts, probe 0x47"| ts["ts.NewDemuxer"]
    h -->|".flv, probe FLV"| flv["flv.NewDemuxer"]
```

`format.RegisterAll()` adds the MP4, TS, RTMP, RTSP, FLV and AAC handlers
to `avutil.DefaultHandlers`. `avutil.Open` picks a handler by URL scheme,
file extension or by probing the first bytes; `avutil.Create` by
extension. Handlers also list the codecs a container can hold
(`mp4.CodecTypes`), which is how a program knows to drop H.265 or Opus
before writing MP4.

## Concurrency rules

| Type | Rule |
|---|---|
| demuxers (`rtsp.Client`, `ts.Demuxer`, ...) | one goroutine reads; `Close` from any goroutine unblocks it |
| muxers (`mp4.Muxer`, ...) | one goroutine writes |
| `pubsub.Queue` | one writer goroutine; any number of cursors, one goroutine each |
| `relay.Hub`, `relay.Stream` | safe from any goroutine; one `Viewer` per reading goroutine |
| `fmp4.MovieFragmenter` | one goroutine |
| `hls.Muxer` | `WritePacket` from one goroutine; `ServeHTTP` from any |
| `webrtcv4.Muxer` | `WritePacket` and `UpdateCodec` from one goroutine; everything else is safe anywhere |
| `CodecData` | immutable, share freely |
| `Packet.Data` | treat as read-only once written to a queue: every reader sees the same slice |

The packages are tested with `go test -race`.

## Writing a new format

1. Build `CodecData` with the `codec/` parsers as soon as the parameters
   are known; return them from `Streams()`.
2. Emit one `Packet` per frame: AVCC video with whole access units, raw
   audio frames, `Time` from the source clock, `IsKeyFrame` set.
3. For a muxer, accept `WriteHeader` once, convert `Time` to your clock,
   and finish files in `WriteTrailer`.
4. Optionally register a `Handler` so `avutil.Open`/`Create` find it.
5. Test with the fake inputs of the existing tests (`format/rtsp/*_test.go`
   builds RTP by hand, `format/webrtcv4` runs a real pion peer).
