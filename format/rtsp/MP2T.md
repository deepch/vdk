# H.264 decode time in MPEG-TS over RTP

Set `client.MP2TDecodeTime = true` before Describe, Streams or ReadPacket.
For automatic reconnect, call `reader.EnableMP2TDecodeTime()` before
Streams or ReadPacket. The setting applies to every new connection.
The default MP2T path still reports relative presentation time. Other RTP
payloads and the public TS demuxer keep their existing behavior.

## Input contract

Use this option only with a static single-program stream carrying whole
188-byte TS packets, single-packet PAT and PMT sections, and one complete
Annex B picture per video PES (up to 16 MiB including the header). The
first H.264 PID is selected. Other elementary streams are ignored.

Each PES must start its elementary payload with an access unit delimiter
(AUD). Include SPS and PPS in band before the first picture's slices.
SEI before slices is accepted and skipped. Ordinary ordered slices (NAL
types 1 or 5) must start at macroblock zero, followed by nonzero starts.
Partitioned slices, arbitrary slice order and additional NAL types are
unsupported. These checks detect extra AUDs, repeated first slices and
continuations. They do not validate the full H.264 picture or detect
unmarked corruption. There is no general access unit reassembly across PES.

The next PES must begin with an AUD to confirm the previous boundary.
The final picture stays pending without this confirmation. An RTP sequence
gap, video continuity counter mismatch, transport error or malformed
framing discards pending data. Reception resumes at a new video PES start.
The reader skips ambiguous pictures and missing or invalid timestamps.
Unsupported sources can therefore reach the codec probe limit.

## Timing and remuxing

Time starts at the first accepted DTS. CompositionTime is signed PTS minus
DTS. Both differences use the shortest signed 33-bit distance in 90 kHz
ticks before conversion to nanoseconds. This assumes gaps and offsets
smaller than half a wrap. Zero is valid. PTS-only PES use PTS as Time's
clock with zero offset. That fallback cannot guarantee increasing decode
times for reordered video. No timing is inferred from frame rate, RTP
timestamps or sender reports. Duration stays unset.

A video discontinuity indicator or SSRC change starts a fresh local time
origin on the next accepted frame. An SSRC change also requires new tables.
Time can move backwards at a reset. Start a new muxing segment there.
ReconnectReader retains its usual keyframe gate and session offset.

The TS muxer adds one second and writes PTS as Time plus CompositionTime.
Its writer omits zero timestamps and conversion can truncate fractional
ticks. Avoid a resulting zero or negative PES clock. The fmp4 muxer
selects version 1 for negative offsets. The classic mp4 muxer writes
unsigned version 0 composition offsets and cannot preserve negative values.
