# Optional audio and video synchronization

Set `Client.SyncAV = true` before SETUP or the first call to Streams or
ReadPacket. For automatic reconnects use
`rtsp.NewReconnect(ctx, uri, rtsp.ReconnectOptions{SyncAV: true})`.
The zero value keeps the historical per-track origin at the first output
frame. Use keyed literals when constructing ReconnectOptions.

Use one packet reader. Serialize PLAY, Streams and codec handoff with
ReadPacket. After HandleCodecDataChange continue reading from the returned
client only. Snapshot can run concurrently. Close can interrupt a blocked
media read.

## Time and ordering

* The RTSP demuxer puts RTP presentation time in `av.Packet.Time`.
  It may be negative or go backwards for reordered pictures. Output stays
  in demux order. This option does not infer DTS, set CompositionTime or
  derive Duration from adjacent packets.
* A unique RTP-Info URL match with rtptime defines time zero for that
  track at the PLAY origin. A valid seq filters older initial RTP packets
  using 16-bit modular order. Zero is valid for both fields. The mapping
  uses the same accepted PLAY and SETUP order as Snapshot. Date is ignored.
* For tracks without rtptime, a matching RTCP sender report gives the NTP
  time at its RTP timestamp. Other timestamps use the signed difference
  divided by the SDP RTP clock rate. A track with both anchors relates NTP
  to PLAY. The first such relation wins. Tracks with rtptime continue to
  use that value directly. Sender clocks must share an NTP time base.
* With no common anchor, the reader estimates offsets from monotonic time
  at first RTP processing. Network jitter, queues and pauses by the caller
  can affect this estimate. No additional media is held waiting for SR.
  Codec probing retains the existing limits of 4096 inputs, 16 MiB and
  10 seconds. Reports available at replay can align those frames before
  delivery. Later corrections change the offset by at most 5% of newly
  advanced media time. Previously delivered packets never change.

## Scope and limits

RTP timestamps unwrap by signed 32-bit differences. Consecutive samples
and anchors must be within half a wrap of the reference. Each track keeps
four pending reports for unmatched SSRCs. Malformed compounds, zero NTP,
old reports and successive reports whose NTP and RTP intervals disagree
by more than a second are ignored. The first matching report is trusted.
Interleaved TCP uses negotiated channels. UDP accepts the configured
server IP and queues up to 32 RTCP datagrams separately, dropping excess.
Reports are processed when RTP arrives. Control traffic cannot renew the
positive RtspTimeout media budget.

One active source is assumed per track. A changed RTP SSRC resets partial
frames and that track's anchors. Late RTP from the immediately preceding
source is ignored until another change or PLAY. A successful repeated PLAY
starts fresh, discarding pending probe data and earlier interleaved blocks.
UDP drops the backlog recorded before the request. In-flight datagrams
from the old PLAY can be indistinguishable without a sequence boundary.

ReconnectReader keeps its keyframe gate and applies one common shift per
replacement session. If the first accepted time is negative, the shift
also compensates for that lead. Subsequent presentation times can still
precede it. MPEG-TS over RTP retains its independent PES timing because
the outer RTP timestamp is not a PES presentation timestamp.
