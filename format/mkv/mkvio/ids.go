// Package mkvio reads and writes the EBML elements of Matroska and WebM
// files. The element IDs below are shared by the demuxer and the muxer.
package mkvio

// Element IDs (RFC 8794, RFC 9559), including the ID marker bits.
const (
	// EBML header
	EBML               uint32 = 0x1A45DFA3
	EBMLVersion        uint32 = 0x4286
	EBMLReadVersion    uint32 = 0x42F7
	EBMLMaxIDLength    uint32 = 0x42F2
	EBMLMaxSizeLength  uint32 = 0x42F3
	DocType            uint32 = 0x4282
	DocTypeVersion     uint32 = 0x4287
	DocTypeReadVersion uint32 = 0x4285

	// Global
	Void  uint32 = 0xEC
	CRC32 uint32 = 0xBF

	// Segment and its top-level children
	Segment     uint32 = 0x18538067
	SeekHead    uint32 = 0x114D9B74
	Info        uint32 = 0x1549A966
	Tracks      uint32 = 0x1654AE6B
	Cluster     uint32 = 0x1F43B675
	Cues        uint32 = 0x1C53BB6B
	Chapters    uint32 = 0x1043A770
	Tags        uint32 = 0x1254C367
	Attachments uint32 = 0x1941A469

	// SeekHead
	Seek         uint32 = 0x4DBB
	SeekID       uint32 = 0x53AB
	SeekPosition uint32 = 0x53AC

	// Info
	TimestampScale uint32 = 0x2AD7B1
	Duration       uint32 = 0x4489
	MuxingApp      uint32 = 0x4D80
	WritingApp     uint32 = 0x5741
	SegmentUID     uint32 = 0x73A4

	// Cluster
	Timestamp      uint32 = 0xE7
	SimpleBlock    uint32 = 0xA3
	BlockGroup     uint32 = 0xA0
	Block          uint32 = 0xA1
	BlockDuration  uint32 = 0x9B
	ReferenceBlock uint32 = 0xFB

	// Tracks
	TrackEntry           uint32 = 0xAE
	TrackNumber          uint32 = 0xD7
	TrackUID             uint32 = 0x73C5
	TrackType            uint32 = 0x83
	FlagEnabled          uint32 = 0xB9
	FlagDefault          uint32 = 0x88
	FlagLacing           uint32 = 0x9C
	DefaultDuration      uint32 = 0x23E383
	Language             uint32 = 0x22B59C
	CodecID              uint32 = 0x86
	CodecPrivate         uint32 = 0x63A2
	CodecDelay           uint32 = 0x56AA
	SeekPreRoll          uint32 = 0x56BB
	Video                uint32 = 0xE0
	PixelWidth           uint32 = 0xB0
	PixelHeight          uint32 = 0xBA
	Audio                uint32 = 0xE1
	SamplingFrequency    uint32 = 0xB5
	Channels             uint32 = 0x9F
	BitDepth             uint32 = 0x6264
	ContentEncodings     uint32 = 0x6D80
	ContentEncoding      uint32 = 0x6240
	ContentEncodingScope uint32 = 0x5032
	ContentEncodingType  uint32 = 0x5033
	ContentCompression   uint32 = 0x5034
	ContentCompAlgo      uint32 = 0x4254
	ContentCompSettings  uint32 = 0x4255

	// Cues
	CuePoint           uint32 = 0xBB
	CueTime            uint32 = 0xB3
	CueTrackPositions  uint32 = 0xB7
	CueTrack           uint32 = 0xF7
	CueClusterPosition uint32 = 0xF1
)

// TrackType values.
const (
	TrackTypeVideo = 1
	TrackTypeAudio = 2
)

// Codec IDs.
const (
	CodecH264   = "V_MPEG4/ISO/AVC"
	CodecH265   = "V_MPEGH/ISO/HEVC"
	CodecAAC    = "A_AAC"
	CodecOpus   = "A_OPUS"
	CodecACM    = "A_MS/ACM" // WAVEFORMATEX in CodecPrivate; G.711 uses it
	CodecPCMBig = "A_PCM/INT/BIG"
	CodecPCMLit = "A_PCM/INT/LIT"
)

// WAVEFORMATEX format tags carried by A_MS/ACM.
const (
	WaveFormatALaw  = 6
	WaveFormatMULaw = 7
)

// UnknownSize is the reserved size value of a master element whose end is
// not known in advance (live streams).
const UnknownSize int64 = -1
