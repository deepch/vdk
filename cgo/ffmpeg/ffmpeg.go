// Package ffmpeg binds FFmpeg's libavcodec and libswresample with cgo: an
// H.264 video decoder that gives image.YCbCr pictures, audio decoders
// (AAC, G.711 A-law and µ-law, Speex), audio encoders (AAC and any other
// FFmpeg encoder by name) and an audio resampler. AudioCodecHandler
// registers them for av/avutil and av/transcode.
//
// The package is optional: the rest of vdk is pure Go and never imports
// it. It needs cgo, pkg-config and the FFmpeg development packages, from
// FFmpeg 4.0 or newer:
//
//	apt install pkg-config libavcodec-dev libavutil-dev libswresample-dev
//	brew install pkg-config ffmpeg
//
// Without them the build stops with "libavcodec/avcodec.h: No such file
// or directory" or "Package libavcodec was not found".
package ffmpeg

/*
#cgo pkg-config: libavcodec libavutil libswresample
#include "ffmpeg.h"
*/
import "C"
import (
	"fmt"
	"runtime"
	"unsafe"
)

const (
	QUIET   = int(C.AV_LOG_QUIET)
	PANIC   = int(C.AV_LOG_PANIC)
	FATAL   = int(C.AV_LOG_FATAL)
	ERROR   = int(C.AV_LOG_ERROR)
	WARNING = int(C.AV_LOG_WARNING)
	INFO    = int(C.AV_LOG_INFO)
	VERBOSE = int(C.AV_LOG_VERBOSE)
	DEBUG   = int(C.AV_LOG_DEBUG)
	TRACE   = int(C.AV_LOG_TRACE)
)

// HasEncoder reports whether FFmpeg has an encoder with this name.
func HasEncoder(name string) bool {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	return C.avcodec_find_encoder_by_name(cname) != nil
}

// HasDecoder reports whether FFmpeg has a decoder with this name.
func HasDecoder(name string) bool {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	return C.avcodec_find_decoder_by_name(cname) != nil
}

// SetLogLevel sets what FFmpeg prints to stderr, e.g. ffmpeg.ERROR.
func SetLogLevel(level int) {
	C.av_log_set_level(C.int(level))
}

// Version returns the libavcodec version, e.g. "61.3.100".
func Version() string {
	v := uint32(C.avcodec_version())
	return fmt.Sprintf("%d.%d.%d", v>>16, v>>8&0xff, v&0xff)
}

// averror formats an FFmpeg error code.
func averror(fn string, ret C.int) error {
	var buf [C.AV_ERROR_MAX_STRING_SIZE]C.char
	C.av_strerror(ret, &buf[0], C.size_t(len(buf)))
	return fmt.Errorf("ffmpeg: %s failed: %s", fn, C.GoString(&buf[0]))
}

type ffctx struct {
	ff C.FFCtx
}

func newFFCtxByCodec(codec *C.AVCodec) (ff *ffctx, err error) {
	ff = &ffctx{}
	ff.ff.codec = codec
	ff.ff.codecCtx = C.avcodec_alloc_context3(codec)
	if ff.ff.codecCtx == nil {
		return nil, fmt.Errorf("ffmpeg: avcodec_alloc_context3 failed")
	}
	ff.ff.profile = C.FF_PROFILE_NONE
	runtime.SetFinalizer(ff, freeFFCtx)
	return
}

func freeFFCtx(self *ffctx) {
	if self == nil {
		return
	}
	C.ff_ctx_free(&self.ff)
}

func (self *ffctx) setExtradata(b []byte) error {
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	if ret := C.ff_set_extradata(self.ff.codecCtx, p, C.int(len(b))); ret < 0 {
		return averror("extradata", ret)
	}
	return nil
}
