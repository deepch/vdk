package mkv

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/mkv/mkvio"
)

const (
	maxHeaderElement = 16 << 20 // EBML header, Info, Tracks
	maxBlock         = 64 << 20
)

var (
	ErrNotMatroska = errors.New("mkv: not a Matroska or WebM file")
	ErrNoStreams   = errors.New("mkv: no supported streams")
)

// stream is a track the demuxer returns packets for.
type stream struct {
	av.CodecData
	info    trackInfo
	idx     int8
	nalLen  int  // H.264/H.265 NAL length size in the file; packets use 4
	isVideo bool // keyframes come from the block flags
}

// Demuxer reads Matroska and WebM. It reads the input once, front to
// back; an io.ReadSeeker only makes skipping faster.
type Demuxer struct {
	r       *mkvio.Reader
	probed  bool
	err     error
	scale   int64 // TimestampScale, ns
	streams []*stream
	byTrack map[uint64]*stream
	codecs  []av.CodecData

	clusterTime int64
	pending     []av.Packet
	group       *blockGroup
}

// blockGroup collects the children of a BlockGroup until its end.
type blockGroup struct {
	end      int64
	block    []byte
	ref      bool
	duration int64
	hasDur   bool
}

// NewDemuxer returns a demuxer that reads from r.
func NewDemuxer(r io.Reader) *Demuxer {
	return &Demuxer{r: mkvio.NewReader(r), scale: int64(time.Millisecond), byTrack: map[uint64]*stream{}}
}

// Streams reads the header up to the first Cluster and returns the
// supported tracks in file order. Unsupported tracks are skipped.
func (d *Demuxer) Streams() ([]av.CodecData, error) {
	if err := d.probe(); err != nil {
		return nil, err
	}
	return d.codecs, nil
}

func (d *Demuxer) probe() error {
	if d.probed {
		return d.err
	}
	d.probed = true
	d.err = d.readHeader()
	return d.err
}

func (d *Demuxer) readHeader() error {
	h, err := d.r.ReadHeader()
	if err != nil || h.ID != mkvio.EBML {
		if err == nil || errors.Is(err, mkvio.ErrInvalidID) || err == io.EOF {
			return ErrNotMatroska
		}
		return fmt.Errorf("mkv: EBML header: %w", err)
	}
	data, err := d.r.ReadData(h, maxHeaderElement)
	if err != nil {
		return fmt.Errorf("mkv: EBML header: %w", err)
	}
	err = eachChild(data, func(el mkvio.Element) error {
		if el.ID == mkvio.DocType {
			if dt := mkvio.String(el.Data); dt != "matroska" && dt != "webm" {
				return fmt.Errorf("mkv: DocType %q", dt)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Find the Segment, skipping anything before it.
	for {
		h, err = d.r.ReadHeader()
		if err != nil {
			return fmt.Errorf("mkv: no Segment: %w", err)
		}
		if h.ID == mkvio.Segment {
			break
		}
		if err = d.skip(h); err != nil {
			return err
		}
	}

	// Read the Segment children up to the first Cluster.
	gotTracks := false
	for {
		h, err = d.r.ReadHeader()
		if err != nil {
			if err == io.EOF && gotTracks {
				break
			}
			return fmt.Errorf("mkv: reading the Segment: %w", err)
		}
		switch h.ID {
		case mkvio.Info:
			data, err := d.r.ReadData(h, maxHeaderElement)
			if err != nil {
				return fmt.Errorf("mkv: Info: %w", err)
			}
			err = eachChild(data, func(el mkvio.Element) error {
				if el.ID == mkvio.TimestampScale {
					v, err := mkvio.Uint(el.Data)
					if err != nil || v == 0 {
						return fmt.Errorf("mkv: bad TimestampScale")
					}
					d.scale = int64(v)
				}
				return nil
			})
			if err != nil {
				return err
			}
		case mkvio.Tracks:
			data, err := d.r.ReadData(h, maxHeaderElement)
			if err != nil {
				return fmt.Errorf("mkv: Tracks: %w", err)
			}
			if err = d.parseTracks(data); err != nil {
				return err
			}
			gotTracks = true
		case mkvio.Cluster:
			if !gotTracks {
				return errors.New("mkv: Cluster before Tracks")
			}
			if err = d.enterCluster(); err != nil {
				return err
			}
		default:
			if err = d.skip(h); err != nil {
				return err
			}
			continue
		}
		if h.ID == mkvio.Cluster {
			break
		}
	}
	if len(d.streams) == 0 {
		return ErrNoStreams
	}
	return nil
}

func (d *Demuxer) parseTracks(data []byte) error {
	return eachChild(data, func(el mkvio.Element) error {
		if el.ID != mkvio.TrackEntry {
			return nil
		}
		t, err := parseTrackEntry(el.Data)
		if err != nil {
			return err
		}
		cd, err := t.codecData()
		if err != nil {
			return nil // unsupported track: its blocks are skipped
		}
		if _, dup := d.byTrack[t.number]; dup {
			return fmt.Errorf("mkv: duplicate track number %d", t.number)
		}
		if len(d.streams) == 127 {
			return nil
		}
		s := &stream{CodecData: cd, info: t, idx: int8(len(d.streams)), isVideo: t.typ == mkvio.TrackTypeVideo}
		if err := s.fixNALLength(); err != nil {
			return err
		}
		d.streams = append(d.streams, s)
		d.byTrack[t.number] = s
		d.codecs = append(d.codecs, s.CodecData)
		return nil
	})
}

// fixNALLength notes the NAL length size of H.264/H.265 tracks and, when
// it is not 4, rebuilds the codec data for the 4-byte lengths that the
// packets will carry.
func (s *stream) fixNALLength() error {
	var err error
	switch c := s.CodecData.(type) {
	case h264parser.CodecData:
		s.nalLen = int(c.RecordInfo.LengthSizeMinusOne) + 1
		if s.nalLen != 4 {
			s.CodecData, err = h264parser.NewCodecDataFromSPSAndPPS(c.SPS(), c.PPS())
		}
	case h265parser.CodecData:
		s.nalLen = int(c.RecordInfo.LengthSizeMinusOne) + 1
		if s.nalLen != 4 {
			s.CodecData, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(c.VPS(), c.SPS(), c.PPS())
		}
	}
	if err != nil {
		return fmt.Errorf("mkv: track %d: %w", s.info.number, err)
	}
	return nil
}

// skip skips an element of known size.
func (d *Demuxer) skip(h mkvio.Header) error {
	if h.Size == mkvio.UnknownSize {
		return fmt.Errorf("mkv: element 0x%X at offset %d has an unknown size", h.ID, h.Pos)
	}
	return d.r.Skip(h.Size)
}

func (d *Demuxer) enterCluster() error {
	d.clusterTime = 0
	return d.flushGroup()
}

// ReadPacket returns the next packet. Time is the presentation time of
// the block (Matroska does not store decode times). It returns io.EOF at
// the end of the input.
func (d *Demuxer) ReadPacket() (av.Packet, error) {
	if err := d.probe(); err != nil {
		return av.Packet{}, err
	}
	for len(d.pending) == 0 {
		if err := d.readElement(); err != nil {
			if err == io.EOF {
				if ferr := d.flushGroup(); ferr != nil {
					return av.Packet{}, ferr
				}
				if len(d.pending) > 0 {
					break
				}
			}
			return av.Packet{}, err
		}
	}
	pkt := d.pending[0]
	d.pending = d.pending[1:]
	return pkt, nil
}

// readElement reads one element of the cluster level. Cluster and
// BlockGroup are entered rather than read whole, so that clusters of
// unknown size work.
func (d *Demuxer) readElement() error {
	if d.group != nil && d.r.Pos() >= d.group.end {
		return d.flushGroup()
	}
	h, err := d.r.ReadHeader()
	if err != nil {
		if err == io.EOF {
			return io.EOF
		}
		return fmt.Errorf("mkv: %w", err)
	}
	if d.group != nil {
		if h.End() < 0 || h.End() > d.group.end {
			return fmt.Errorf("mkv: element 0x%X overruns its BlockGroup", h.ID)
		}
		switch h.ID {
		case mkvio.Block:
			d.group.block, err = d.r.ReadData(h, maxBlock)
		case mkvio.ReferenceBlock:
			d.group.ref = true
			err = d.skip(h)
		case mkvio.BlockDuration:
			var b []byte
			if b, err = d.r.ReadData(h, 8); err == nil {
				var v uint64
				v, err = mkvio.Uint(b)
				d.group.duration, d.group.hasDur = int64(v), true
			}
		default:
			err = d.skip(h)
		}
		if err != nil {
			return fmt.Errorf("mkv: BlockGroup: %w", err)
		}
		return nil
	}
	switch h.ID {
	case mkvio.Cluster:
		return d.enterCluster()
	case mkvio.Segment:
		// a chained segment: header elements follow, the streams must match
		return nil
	case mkvio.Timestamp:
		b, err := d.r.ReadData(h, 8)
		if err != nil {
			return fmt.Errorf("mkv: Cluster Timestamp: %w", err)
		}
		v, err := mkvio.Uint(b)
		if err != nil {
			return fmt.Errorf("mkv: Cluster Timestamp: %w", err)
		}
		d.clusterTime = int64(v)
		return nil
	case mkvio.SimpleBlock:
		data, err := d.r.ReadData(h, maxBlock)
		if err != nil {
			return fmt.Errorf("mkv: SimpleBlock: %w", err)
		}
		blk, err := mkvio.ParseBlock(data)
		if err != nil {
			return err
		}
		return d.addBlock(blk, blk.Keyframe(), 0, false)
	case mkvio.BlockGroup:
		if h.Size == mkvio.UnknownSize {
			return fmt.Errorf("mkv: BlockGroup at offset %d has an unknown size", h.Pos)
		}
		d.group = &blockGroup{end: h.End()}
		return nil
	case mkvio.EBML:
		// a chained stream (e.g. a restarted live stream): skip its header
		return d.skip(h)
	}
	return d.skip(h)
}

func (d *Demuxer) flushGroup() error {
	g := d.group
	d.group = nil
	if g == nil || g.block == nil {
		return nil
	}
	blk, err := mkvio.ParseBlock(g.block)
	if err != nil {
		return err
	}
	return d.addBlock(blk, !g.ref, g.duration, g.hasDur)
}

func (d *Demuxer) addBlock(blk mkvio.BlockData, key bool, duration int64, hasDur bool) error {
	s, ok := d.byTrack[blk.Track]
	if !ok {
		return nil
	}
	t := time.Duration((d.clusterTime + int64(blk.Timestamp)) * d.scale)
	var total time.Duration
	if hasDur {
		total = time.Duration(duration * d.scale)
	}
	for _, frame := range blk.Frames {
		if len(s.info.stripped) > 0 {
			frame = append(append([]byte(nil), s.info.stripped...), frame...)
		}
		pkt := av.Packet{Idx: s.idx, Time: t, IsKeyFrame: !s.isVideo || key, Data: frame}
		if s.isVideo {
			data, err := s.toLength4(frame)
			if err != nil {
				return err
			}
			pkt.Data = data
		}
		switch {
		case hasDur && len(blk.Frames) == 1:
			pkt.Duration = total
		case s.info.defaultDuration > 0:
			pkt.Duration = time.Duration(s.info.defaultDuration)
		default:
			if a, ok := s.CodecData.(av.AudioCodecData); ok {
				pkt.Duration, _ = a.PacketDuration(frame)
			}
		}
		d.pending = append(d.pending, pkt)
		t += pkt.Duration
	}
	return nil
}

// toLength4 rewrites NAL units with 1, 2 or 3-byte lengths to 4-byte ones.
func (s *stream) toLength4(frame []byte) ([]byte, error) {
	if s.nalLen == 4 || s.nalLen == 0 {
		return frame, nil
	}
	out := make([]byte, 0, len(frame)+len(frame)/8+8)
	for len(frame) > 0 {
		if len(frame) < s.nalLen {
			return nil, fmt.Errorf("mkv: track %d: truncated NAL length", s.info.number)
		}
		n := 0
		for _, c := range frame[:s.nalLen] {
			n = n<<8 | int(c)
		}
		frame = frame[s.nalLen:]
		if n > len(frame) {
			return nil, fmt.Errorf("mkv: track %d: NAL unit overruns the block", s.info.number)
		}
		out = append(out, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		out = append(out, frame[:n]...)
		frame = frame[n:]
	}
	return out, nil
}
