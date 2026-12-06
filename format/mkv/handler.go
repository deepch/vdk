package mkv

import (
	"io"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
)

func probe(b []byte) bool {
	return len(b) >= 4 && b[0] == 0x1A && b[1] == 0x45 && b[2] == 0xDF && b[3] == 0xA3
}

// Handler registers .mkv for reading and writing. Writing to a file gives
// a seekable file with Cues; writing to a pipe or socket gives a live
// stream.
func Handler(h *avutil.RegisterHandler) {
	h.Ext = ".mkv"
	h.Probe = probe
	h.ReaderDemuxer = func(r io.Reader) av.Demuxer {
		return NewDemuxer(r)
	}
	h.WriterMuxer = func(w io.Writer) av.Muxer {
		return NewMuxer(w)
	}
	h.CodecTypes = CodecTypes
}

// WebMHandler registers .webm for reading only: the muxer writes Matroska
// codecs (H.264, H.265, AAC, G.711) that WebM does not allow.
func WebMHandler(h *avutil.RegisterHandler) {
	h.Ext = ".webm"
	h.Probe = probe
	h.ReaderDemuxer = func(r io.Reader) av.Demuxer {
		return NewDemuxer(r)
	}
	h.CodecTypes = CodecTypes
}
