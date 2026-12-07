package ffmpeg

/*
#include "ffmpeg.h"

// ff_ycbcr checks that frame is 8-bit planar YUV and gives the chroma
// subsampling shifts; it returns the pixel format name otherwise.
static const char *ff_ycbcr(AVFrame *frame, int *log2w, int *log2h) {
	const AVPixFmtDescriptor *d = av_pix_fmt_desc_get(frame->format);
	if (d == NULL)
		return "unknown";
	if (!(d->flags & AV_PIX_FMT_FLAG_PLANAR) || (d->flags & AV_PIX_FMT_FLAG_RGB) ||
	    d->nb_components < 3 || d->comp[0].depth != 8)
		return d->name;
	*log2w = d->log2_chroma_w;
	*log2h = d->log2_chroma_h;
	return NULL;
}
*/
import "C"
import (
	"fmt"
	"image"
	"runtime"
	"unsafe"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
)

// VideoDecoder decodes H.264 into pictures. It is not safe for concurrent
// use.
type VideoDecoder struct {
	ff        *ffctx
	Extradata []byte
}

// Setup opens the decoder with Extradata. NewVideoDecoder calls it.
func (self *VideoDecoder) Setup() (err error) {
	if err = self.ff.setExtradata(self.Extradata); err != nil {
		return
	}
	if ret := C.ff_open(&self.ff.ff); ret < 0 {
		return averror("decoder: avcodec_open2", ret)
	}
	return
}

// VideoFrame is a decoded picture. Image points into FFmpeg memory: it is
// valid until Free, which a finalizer also calls, so keep the VideoFrame
// while using Image, or copy it.
type VideoFrame struct {
	Image image.YCbCr
	frame *C.AVFrame
}

// Free releases the picture.
func (self *VideoFrame) Free() {
	self.Image = image.YCbCr{}
	C.av_frame_free(&self.frame)
}

func freeVideoFrame(self *VideoFrame) {
	self.Free()
}

var subsampleRatios = map[[2]C.int]image.YCbCrSubsampleRatio{
	{0, 0}: image.YCbCrSubsampleRatio444,
	{1, 0}: image.YCbCrSubsampleRatio422,
	{1, 1}: image.YCbCrSubsampleRatio420,
	{0, 1}: image.YCbCrSubsampleRatio440,
	{2, 0}: image.YCbCrSubsampleRatio411,
	{2, 1}: image.YCbCrSubsampleRatio410,
}

// newVideoFrame wraps frame, which it frees on error.
func newVideoFrame(frame *C.AVFrame) (*VideoFrame, error) {
	var log2w, log2h C.int
	if name := C.ff_ycbcr(frame, &log2w, &log2h); name != nil {
		C.av_frame_free(&frame)
		return nil, fmt.Errorf("ffmpeg: pixel format %s is not 8-bit YCbCr", C.GoString(name))
	}
	ratio, ok := subsampleRatios[[2]C.int{log2w, log2h}]
	if !ok {
		C.av_frame_free(&frame)
		return nil, fmt.Errorf("ffmpeg: chroma subsampling %d,%d is not supported", log2w, log2h)
	}
	w, h := int(frame.width), int(frame.height)
	ys, cs := int(frame.linesize[0]), int(frame.linesize[1])
	ch := (h + 1<<log2h - 1) >> log2h
	img := &VideoFrame{Image: image.YCbCr{
		Y:              unsafe.Slice((*byte)(frame.data[0]), ys*h),
		Cb:             unsafe.Slice((*byte)(frame.data[1]), cs*ch),
		Cr:             unsafe.Slice((*byte)(frame.data[2]), cs*ch),
		YStride:        ys,
		CStride:        cs,
		SubsampleRatio: ratio,
		Rect:           image.Rect(0, 0, w, h),
	}, frame: frame}
	runtime.SetFinalizer(img, freeVideoFrame)
	return img, nil
}

// Decode decodes one packet (an access unit in AVCC form, as demuxers
// give it) and returns the next picture, or nil while the decoder needs
// more packets.
func (self *VideoDecoder) Decode(pkt []byte) (img *VideoFrame, err error) {
	if len(pkt) == 0 {
		return nil, nil
	}
	frame := C.av_frame_alloc()
	ret := C.ff_decode(self.ff.ff.codecCtx, frame, unsafe.Pointer(&pkt[0]), C.int(len(pkt)))
	if ret <= 0 {
		C.av_frame_free(&frame)
		if ret < 0 {
			err = averror("decode video", ret)
		}
		return
	}
	return newVideoFrame(frame)
}

// DecodeSingle decodes one packet into a picture without waiting for the
// following packets: when the decoder holds the picture back it is
// drained, then reset. Use it for single key frames such as snapshots.
func (self *VideoDecoder) DecodeSingle(pkt []byte) (img *VideoFrame, err error) {
	if img, err = self.Decode(pkt); img != nil || err != nil {
		return
	}
	ctx := self.ff.ff.codecCtx
	defer C.avcodec_flush_buffers(ctx)
	frame := C.av_frame_alloc()
	ret := C.ff_decode(ctx, frame, nil, 0)
	if ret <= 0 {
		C.av_frame_free(&frame)
		if ret < 0 {
			err = averror("decode video", ret)
		}
		return
	}
	return newVideoFrame(frame)
}

// Close frees the decoder.
func (self *VideoDecoder) Close() {
	freeFFCtx(self.ff)
}

// NewVideoDecoder opens a decoder for stream, which must be H.264
// (h264parser.CodecData).
func NewVideoDecoder(stream av.CodecData) (dec *VideoDecoder, err error) {
	_dec := &VideoDecoder{}
	var id uint32

	switch stream.Type() {
	case av.H264:
		h264, ok := stream.(h264parser.CodecData)
		if !ok {
			return nil, fmt.Errorf("ffmpeg: H264 CodecData must be h264parser.CodecData")
		}
		_dec.Extradata = h264.AVCDecoderConfRecordBytes()
		id = C.AV_CODEC_ID_H264

	default:
		err = fmt.Errorf("ffmpeg: NewVideoDecoder codec=%v unsupported", stream.Type())
		return
	}

	c := C.avcodec_find_decoder(id)
	if c == nil || C.avcodec_get_type(id) != C.AVMEDIA_TYPE_VIDEO {
		err = fmt.Errorf("ffmpeg: cannot find video decoder codecId=%d", id)
		return
	}

	if _dec.ff, err = newFFCtxByCodec(c); err != nil {
		return
	}
	if err = _dec.Setup(); err != nil {
		return
	}

	dec = _dec
	return
}
