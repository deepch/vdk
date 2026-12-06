package mkv

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/mkv/mkvio"
	"github.com/deepch/vdk/utils/bits/pio"
)

const (
	timestampScale = time.Millisecond // Info TimestampScale: block times in ms
	// audio-only clusters, and video clusters without keyframes, are cut
	// after this long
	maxClusterDuration = 5 * time.Second
	seekHeadSpace      = 96 // bytes reserved for the SeekHead after the Segment header
)

var (
	ErrHeaderNotWritten = errors.New("mkv: WriteHeader was not called")
	ErrTrailerWritten   = errors.New("mkv: WriteTrailer was already called")
)

// Muxer writes Matroska. With an io.WriteSeeker that can seek it writes a
// file: clusters of known size, Cues, a SeekHead and the duration. With any
// other io.Writer it writes a live stream: Segment and Clusters of unknown
// size, every packet flushed as soon as it is written.
type Muxer struct {
	w    io.Writer
	ws   io.WriteSeeker // nil in live mode
	base int64          // offset of the first byte in ws
	bufw *bufio.Writer
	pos  int64 // bytes written, relative to base

	tracks   []trackInfo
	hasVideo bool

	segmentSizePos int64 // relative offsets of the fields patched by WriteTrailer
	segmentData    int64
	durationPos    int64
	infoPos        int64 // relative to segmentData
	tracksPos      int64

	cluster        []byte // seekable mode: the open cluster
	clusterOpen    bool
	clusterBlocks  int
	clusterTime    int64 // ms
	clusterPos     int64 // relative to segmentData
	clusterHasKey  bool
	cues           []byte
	end            int64 // ms, end of the last packet
	headerWritten  bool
	trailerWritten bool
}

// NewMuxer returns a muxer that writes to w. A seekable w gets a complete
// file with Cues; anything else gets a live stream.
func NewMuxer(w io.Writer) *Muxer {
	m := &Muxer{w: w, bufw: bufio.NewWriterSize(w, pio.RecommendBufioSize)}
	if ws, ok := w.(io.WriteSeeker); ok {
		if pos, err := ws.Seek(0, io.SeekCurrent); err == nil {
			m.ws, m.base = ws, pos
		}
	}
	return m
}

// Live reports whether the muxer writes a live stream (unknown sizes, no
// Cues).
func (m *Muxer) Live() bool { return m.ws == nil }

func (m *Muxer) write(b []byte) error {
	n, err := m.bufw.Write(b)
	m.pos += int64(n)
	return err
}

// WriteHeader writes the EBML header, the Segment header, Info and Tracks.
func (m *Muxer) WriteHeader(streams []av.CodecData) error {
	if m.headerWritten {
		return errors.New("mkv: WriteHeader was already called")
	}
	if len(streams) == 0 {
		return errors.New("mkv: no streams")
	}
	if len(streams) > 127 {
		return fmt.Errorf("mkv: %d streams, at most 127 are supported", len(streams))
	}
	m.tracks = m.tracks[:0]
	for i, s := range streams {
		t, err := newTrackInfo(s)
		if err != nil {
			return fmt.Errorf("%w (stream %d)", err, i)
		}
		t.number = uint64(i + 1)
		m.tracks = append(m.tracks, t)
		if t.typ == mkvio.TrackTypeVideo {
			m.hasVideo = true
		}
	}

	var ebml []byte
	ebml = mkvio.AppendUint(ebml, mkvio.EBMLVersion, 1)
	ebml = mkvio.AppendUint(ebml, mkvio.EBMLReadVersion, 1)
	ebml = mkvio.AppendUint(ebml, mkvio.EBMLMaxIDLength, 4)
	ebml = mkvio.AppendUint(ebml, mkvio.EBMLMaxSizeLength, 8)
	ebml = mkvio.AppendString(ebml, mkvio.DocType, "matroska")
	ebml = mkvio.AppendUint(ebml, mkvio.DocTypeVersion, 4)
	ebml = mkvio.AppendUint(ebml, mkvio.DocTypeReadVersion, 2)
	b := mkvio.AppendMaster(nil, mkvio.EBML, ebml)

	b = mkvio.AppendID(b, mkvio.Segment)
	m.segmentSizePos = int64(len(b))
	b = mkvio.AppendUnknownSize(b)
	m.segmentData = int64(len(b))
	if !m.Live() {
		b = mkvio.AppendVoid(b, seekHeadSpace)
	}

	var info []byte
	info = mkvio.AppendUint(info, mkvio.TimestampScale, uint64(timestampScale))
	info = mkvio.AppendString(info, mkvio.MuxingApp, "vdk")
	info = mkvio.AppendString(info, mkvio.WritingApp, "vdk")
	if !m.Live() {
		info = mkvio.AppendFloat(info, mkvio.Duration, 0)
		m.durationPos = int64(len(b)) + int64(mkvio.SizeLen(int64(len(info)))) + 4 + int64(len(info)) - 8
	}
	m.infoPos = int64(len(b)) - m.segmentData
	b = mkvio.AppendMaster(b, mkvio.Info, info)

	var tracks []byte
	for _, t := range m.tracks {
		tracks = t.appendTrackEntry(tracks)
	}
	m.tracksPos = int64(len(b)) - m.segmentData
	b = mkvio.AppendMaster(b, mkvio.Tracks, tracks)

	m.segmentSizePos += m.pos
	m.segmentData += m.pos
	m.durationPos += m.pos
	if err := m.write(b); err != nil {
		return err
	}
	m.headerWritten = true
	if m.Live() {
		return m.bufw.Flush()
	}
	return nil
}

// WritePacket writes one packet as a SimpleBlock. H.264 and H.265 data may
// be length prefixed (AVCC) or Annex B.
func (m *Muxer) WritePacket(pkt av.Packet) error {
	if !m.headerWritten {
		return ErrHeaderNotWritten
	}
	if m.trailerWritten {
		return ErrTrailerWritten
	}
	if pkt.Idx < 0 || int(pkt.Idx) >= len(m.tracks) {
		return fmt.Errorf("mkv: packet for stream %d, the header has %d streams", pkt.Idx, len(m.tracks))
	}
	t := &m.tracks[pkt.Idx]
	video := t.typ == mkvio.TrackTypeVideo
	key := pkt.IsKeyFrame || !video
	data := pkt.Data
	if video {
		data = lengthPrefixed(data)
	}

	pts := int64((pkt.Time + pkt.CompositionTime) / timestampScale)
	if pts < 0 {
		pts = 0
	}
	if end := int64((pkt.Time + pkt.CompositionTime + pkt.Duration) / timestampScale); end > m.end {
		m.end = end
	}
	if pts > m.end {
		m.end = pts
	}

	rel := pts - m.clusterTime
	newCluster := !m.clusterOpen || rel < -1<<15 || rel >= 1<<15
	if m.clusterBlocks > 0 {
		switch {
		case video && pkt.IsKeyFrame:
			newCluster = true
		case (!m.hasVideo || !m.clusterHasKey) && rel >= int64(maxClusterDuration/timestampScale):
			newCluster = true
		}
	}
	if newCluster {
		if err := m.closeCluster(); err != nil {
			return err
		}
		if err := m.openCluster(pts, key && (video || !m.hasVideo), int(pkt.Idx)); err != nil {
			return err
		}
		rel = 0
	}
	if video && pkt.IsKeyFrame {
		m.clusterHasKey = true
	}

	blk := mkvio.AppendSimpleBlock(nil, t.number, int16(rel), key, data)
	m.clusterBlocks++
	if m.Live() {
		if err := m.write(blk); err != nil {
			return err
		}
		return m.bufw.Flush()
	}
	m.cluster = append(m.cluster, blk...)
	return nil
}

func (m *Muxer) openCluster(ms int64, cue bool, idx int) error {
	m.clusterOpen, m.clusterBlocks, m.clusterTime, m.clusterHasKey = true, 0, ms, false
	m.clusterPos = m.pos - m.segmentData
	ts := mkvio.AppendUint(nil, mkvio.Timestamp, uint64(ms))
	if m.Live() {
		b := mkvio.AppendUnknownSize(mkvio.AppendID(nil, mkvio.Cluster))
		return m.write(append(b, ts...))
	}
	m.cluster = append(m.cluster[:0], ts...)
	if cue {
		var pos []byte
		pos = mkvio.AppendUint(pos, mkvio.CueTrack, m.tracks[idx].number)
		pos = mkvio.AppendUint(pos, mkvio.CueClusterPosition, uint64(m.clusterPos))
		var point []byte
		point = mkvio.AppendUint(point, mkvio.CueTime, uint64(ms))
		point = mkvio.AppendMaster(point, mkvio.CueTrackPositions, pos)
		m.cues = mkvio.AppendMaster(m.cues, mkvio.CuePoint, point)
	}
	return nil
}

func (m *Muxer) closeCluster() error {
	if !m.clusterOpen {
		return nil
	}
	m.clusterOpen = false
	if m.Live() {
		return nil
	}
	b := mkvio.AppendMaster(nil, mkvio.Cluster, m.cluster)
	m.cluster = m.cluster[:0]
	return m.write(b)
}

// WriteTrailer closes the last cluster. For a file it also writes Cues and
// fills in the SeekHead, the duration and the Segment size.
func (m *Muxer) WriteTrailer() error {
	if !m.headerWritten {
		return ErrHeaderNotWritten
	}
	if m.trailerWritten {
		return ErrTrailerWritten
	}
	m.trailerWritten = true
	if err := m.closeCluster(); err != nil {
		return err
	}
	if m.Live() {
		return m.bufw.Flush()
	}

	var cuesPos int64 = -1
	if len(m.cues) > 0 {
		cuesPos = m.pos - m.segmentData
		if err := m.write(mkvio.AppendMaster(nil, mkvio.Cues, m.cues)); err != nil {
			return err
		}
	}
	if err := m.bufw.Flush(); err != nil {
		return err
	}
	end := m.pos

	seek := func(b []byte, id uint32, pos int64) []byte {
		var s []byte
		s = mkvio.AppendBinary(s, mkvio.SeekID, mkvio.AppendID(nil, id))
		s = mkvio.AppendUint(s, mkvio.SeekPosition, uint64(pos))
		return mkvio.AppendMaster(b, mkvio.Seek, s)
	}
	var heads []byte
	heads = seek(heads, mkvio.Info, m.infoPos)
	heads = seek(heads, mkvio.Tracks, m.tracksPos)
	if cuesPos >= 0 {
		heads = seek(heads, mkvio.Cues, cuesPos)
	}
	sh := mkvio.AppendMaster(nil, mkvio.SeekHead, heads)
	if rest := seekHeadSpace - len(sh); rest >= 2 {
		sh = mkvio.AppendVoid(sh, rest)
	} else if rest != 0 {
		return fmt.Errorf("mkv: SeekHead of %d bytes does not fit", len(sh))
	}

	var dur []byte
	dur = mkvio.AppendFloat(dur, mkvio.Duration, float64(m.end))
	patches := []struct {
		pos  int64
		data []byte
	}{
		{m.segmentSizePos, mkvio.AppendSizeN(nil, end-m.segmentData, 8)},
		{m.segmentData, sh},
		{m.durationPos, dur[len(dur)-8:]},
	}
	for _, p := range patches {
		if _, err := m.ws.Seek(m.base+p.pos, io.SeekStart); err != nil {
			return err
		}
		if _, err := m.ws.Write(p.data); err != nil {
			return err
		}
	}
	_, err := m.ws.Seek(m.base+end, io.SeekStart)
	return err
}

// lengthPrefixed returns H.264/H.265 data as NAL units with 4-byte lengths.
// Annex B input (start codes) is converted.
func lengthPrefixed(data []byte) []byte {
	nalus, typ := h264parser.SplitNALUs(data)
	if typ != h264parser.NALU_ANNEXB {
		return data
	}
	n := 0
	for _, nalu := range nalus {
		n += 4 + len(nalu)
	}
	out := make([]byte, 0, n)
	for _, nalu := range nalus {
		out = append(out, byte(len(nalu)>>24), byte(len(nalu)>>16), byte(len(nalu)>>8), byte(len(nalu)))
		out = append(out, nalu...)
	}
	return out
}
