package ffmpeg

/*
#include "ffmpeg.h"
*/
import "C"
import (
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/avutil"
	"github.com/deepch/vdk/codec/aacparser"
)

const debug = false

// Resampler converts audio frames to OutSampleFormat, OutChannelLayout
// and OutSampleRate with libswresample. The input format may change
// between frames: the samples still buffered for the old format come out
// first. It is not safe for concurrent use.
type Resampler struct {
	inSampleFormat, OutSampleFormat   av.SampleFormat
	inChannelLayout, OutChannelLayout av.ChannelLayout
	inSampleRate, OutSampleRate       int
	swr                               *C.SwrContext
}

// planes gives the number of data planes and the bytes per sample in each.
func planes(f av.SampleFormat, ch av.ChannelLayout) (n, bytesPerSample int) {
	if f.IsPlanar() {
		return ch.Count(), f.BytesPerSample()
	}
	return 1, f.BytesPerSample() * ch.Count()
}

// convert runs swr_convert; in.SampleCount == 0 drains the samples
// libswresample buffers.
func (self *Resampler) convert(in av.AudioFrame) (out av.AudioFrame, err error) {
	var pin runtime.Pinner
	defer pin.Unpin()

	var inData []*C.uint8_t
	if in.SampleCount > 0 {
		n, bps := planes(self.inSampleFormat, self.inChannelLayout)
		if len(in.Data) < n {
			return out, fmt.Errorf("ffmpeg: resample: %d data planes, %v %v needs %d", len(in.Data), in.SampleFormat, in.ChannelLayout, n)
		}
		inData = make([]*C.uint8_t, n)
		for i := range inData {
			if len(in.Data[i]) < in.SampleCount*bps {
				return out, fmt.Errorf("ffmpeg: resample: plane %d has %d bytes for %d samples", i, len(in.Data[i]), in.SampleCount)
			}
			p := &in.Data[i][0]
			pin.Pin(p)
			inData[i] = (*C.uint8_t)(unsafe.Pointer(p))
		}
	}

	outCount := int(C.swr_get_out_samples(self.swr, C.int(in.SampleCount)))
	out.SampleFormat = self.OutSampleFormat
	out.ChannelLayout = self.OutChannelLayout
	out.SampleRate = self.OutSampleRate
	if outCount <= 0 {
		return
	}
	n, bps := planes(self.OutSampleFormat, self.OutChannelLayout)
	out.Data = make([][]byte, n)
	outData := make([]*C.uint8_t, n)
	for i := range out.Data {
		out.Data[i] = make([]byte, outCount*bps)
		pin.Pin(&out.Data[i][0])
		outData[i] = (*C.uint8_t)(unsafe.Pointer(&out.Data[i][0]))
	}
	var inPtr **C.uint8_t
	if len(inData) > 0 {
		inPtr = &inData[0]
	}
	ret := C.ff_swr_convert(self.swr, &outData[0], C.int(outCount), inPtr, C.int(in.SampleCount))
	if ret < 0 {
		return out, averror("swr_convert", ret)
	}
	out.SampleCount = int(ret)
	for i := range out.Data {
		out.Data[i] = out.Data[i][:out.SampleCount*bps]
	}
	return
}

// Resample converts one frame. The result may hold fewer or more samples
// than the input scaled by the rate ratio: libswresample keeps a few
// samples for the filter.
func (self *Resampler) Resample(in av.AudioFrame) (out av.AudioFrame, err error) {
	formatChange := self.swr == nil || in.SampleRate != self.inSampleRate || in.SampleFormat != self.inSampleFormat || in.ChannelLayout != self.inChannelLayout

	var flush av.AudioFrame
	if formatChange {
		if self.swr != nil {
			if flush, err = self.convert(av.AudioFrame{}); err != nil {
				return
			}
		} else {
			runtime.SetFinalizer(self, func(self *Resampler) {
				self.Close()
			})
		}
		C.swr_free(&self.swr)
		self.inSampleFormat = in.SampleFormat
		self.inSampleRate = in.SampleRate
		self.inChannelLayout = in.ChannelLayout
		self.swr = C.ff_swr_new(
			channelLayoutAV2FF(self.inChannelLayout), C.int(sampleFormatAV2FF(self.inSampleFormat)), C.int(self.inSampleRate),
			channelLayoutAV2FF(self.OutChannelLayout), C.int(sampleFormatAV2FF(self.OutSampleFormat)), C.int(self.OutSampleRate),
		)
		if self.swr == nil {
			err = fmt.Errorf("ffmpeg: resampler %v %v %d -> %v %v %d: swr_init failed",
				in.SampleFormat, in.ChannelLayout, in.SampleRate, self.OutSampleFormat, self.OutChannelLayout, self.OutSampleRate)
			return
		}
	}

	if in.SampleCount == 0 {
		return flush, nil
	}
	if out, err = self.convert(in); err != nil {
		return
	}
	if flush.SampleCount > 0 {
		if out.SampleCount > 0 {
			out = flush.Concat(out)
		} else {
			out = flush
		}
	}
	return
}

// Close frees the resampler.
func (self *Resampler) Close() {
	C.swr_free(&self.swr)
}

// AudioEncoder encodes audio frames, resampling them first when their
// format differs from the encoder's. It is not safe for concurrent use.
type AudioEncoder struct {
	ff               *ffctx
	SampleRate       int
	Bitrate          int
	ChannelLayout    av.ChannelLayout
	SampleFormat     av.SampleFormat
	FrameSampleCount int
	framebuf         av.AudioFrame
	codecData        av.AudioCodecData
	resampler        *Resampler
	pts              int64
}

func sampleFormatAV2FF(sampleFormat av.SampleFormat) (ffsamplefmt int32) {
	switch sampleFormat {
	case av.U8:
		ffsamplefmt = C.AV_SAMPLE_FMT_U8
	case av.S16:
		ffsamplefmt = C.AV_SAMPLE_FMT_S16
	case av.S32:
		ffsamplefmt = C.AV_SAMPLE_FMT_S32
	case av.FLT:
		ffsamplefmt = C.AV_SAMPLE_FMT_FLT
	case av.DBL:
		ffsamplefmt = C.AV_SAMPLE_FMT_DBL
	case av.U8P:
		ffsamplefmt = C.AV_SAMPLE_FMT_U8P
	case av.S16P:
		ffsamplefmt = C.AV_SAMPLE_FMT_S16P
	case av.S32P:
		ffsamplefmt = C.AV_SAMPLE_FMT_S32P
	case av.FLTP:
		ffsamplefmt = C.AV_SAMPLE_FMT_FLTP
	case av.DBLP:
		ffsamplefmt = C.AV_SAMPLE_FMT_DBLP
	}
	return
}

func sampleFormatFF2AV(ffsamplefmt int32) (sampleFormat av.SampleFormat) {
	switch ffsamplefmt {
	case C.AV_SAMPLE_FMT_U8: ///< unsigned 8 bits
		sampleFormat = av.U8
	case C.AV_SAMPLE_FMT_S16: ///< signed 16 bits
		sampleFormat = av.S16
	case C.AV_SAMPLE_FMT_S32: ///< signed 32 bits
		sampleFormat = av.S32
	case C.AV_SAMPLE_FMT_FLT: ///< float
		sampleFormat = av.FLT
	case C.AV_SAMPLE_FMT_DBL: ///< double
		sampleFormat = av.DBL
	case C.AV_SAMPLE_FMT_U8P: ///< unsigned 8 bits, planar
		sampleFormat = av.U8P
	case C.AV_SAMPLE_FMT_S16P: ///< signed 16 bits, planar
		sampleFormat = av.S16P
	case C.AV_SAMPLE_FMT_S32P: ///< signed 32 bits, planar
		sampleFormat = av.S32P
	case C.AV_SAMPLE_FMT_FLTP: ///< float, planar
		sampleFormat = av.FLTP
	case C.AV_SAMPLE_FMT_DBLP: ///< double, planar
		sampleFormat = av.DBLP
	}
	return
}

func (self *AudioEncoder) SetSampleFormat(fmt av.SampleFormat) (err error) {
	self.SampleFormat = fmt
	return
}

func (self *AudioEncoder) SetSampleRate(rate int) (err error) {
	self.SampleRate = rate
	return
}

func (self *AudioEncoder) SetChannelLayout(ch av.ChannelLayout) (err error) {
	self.ChannelLayout = ch
	return
}

func (self *AudioEncoder) SetBitrate(bitrate int) (err error) {
	self.Bitrate = bitrate
	return
}

func (self *AudioEncoder) SetOption(key string, val interface{}) (err error) {
	ff := &self.ff.ff

	sval := fmt.Sprint(val)
	if key == "profile" {
		csval := C.CString(sval)
		defer C.free(unsafe.Pointer(csval))
		ff.profile = C.ff_profile_name_to_int(ff.codec, csval)
		if ff.profile == C.FF_PROFILE_NONE {
			err = fmt.Errorf("ffmpeg: profile `%s` invalid", sval)
			return
		}
		return
	}

	ckey, cval := C.CString(key), C.CString(sval)
	defer C.free(unsafe.Pointer(ckey))
	defer C.free(unsafe.Pointer(cval))
	C.av_dict_set(&ff.options, ckey, cval, 0)
	return
}

func (self *AudioEncoder) GetOption(key string, val interface{}) (err error) {
	ff := &self.ff.ff
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	entry := C.av_dict_get(ff.options, ckey, nil, 0)
	if entry == nil {
		err = fmt.Errorf("ffmpeg: GetOption failed: `%s` not exists", key)
		return
	}
	switch p := val.(type) {
	case *string:
		*p = C.GoString(entry.value)
	case *int:
		fmt.Sscanf(C.GoString(entry.value), "%d", p)
	default:
		err = fmt.Errorf("ffmpeg: GetOption failed: val must be *string or *int receiver")
		return
	}
	return
}

// Setup opens the encoder; Encode and CodecData call it when needed. The
// unset fields get defaults: the encoder's first sample format, 44100 Hz
// and stereo.
func (self *AudioEncoder) Setup() (err error) {
	ff := &self.ff.ff

	ff.frame = C.av_frame_alloc()

	if self.SampleFormat == av.SampleFormat(0) {
		self.SampleFormat = sampleFormatFF2AV(int32(C.ff_default_sample_fmt(ff.codecCtx, ff.codec)))
	}
	if self.SampleRate == 0 {
		self.SampleRate = 44100
	}
	if self.ChannelLayout == av.ChannelLayout(0) {
		self.ChannelLayout = av.CH_STEREO
	}

	ff.codecCtx.sample_fmt = sampleFormatAV2FF(self.SampleFormat)
	ff.codecCtx.sample_rate = C.int(self.SampleRate)
	ff.codecCtx.time_base = C.AVRational{num: 1, den: C.int(self.SampleRate)}
	ff.codecCtx.bit_rate = C.int64_t(self.Bitrate)
	C.ff_set_ctx_layout(ff.codecCtx, channelLayoutAV2FF(self.ChannelLayout))
	ff.codecCtx.strict_std_compliance = C.FF_COMPLIANCE_EXPERIMENTAL
	ff.codecCtx.flags = C.AV_CODEC_FLAG_GLOBAL_HEADER
	ff.codecCtx.profile = ff.profile

	if ret := C.ff_open(ff); ret < 0 {
		err = averror("encoder: avcodec_open2", ret)
		return
	}
	self.SampleFormat = sampleFormatFF2AV(ff.codecCtx.sample_fmt)
	if ff.codec.capabilities&C.AV_CODEC_CAP_VARIABLE_FRAME_SIZE == 0 {
		self.FrameSampleCount = int(ff.codecCtx.frame_size)
	}

	extradata := C.GoBytes(unsafe.Pointer(ff.codecCtx.extradata), ff.codecCtx.extradata_size)

	switch ff.codecCtx.codec_id {
	case C.AV_CODEC_ID_AAC:
		if self.codecData, err = aacparser.NewCodecDataFromMPEG4AudioConfigBytes(extradata); err != nil {
			return
		}

	default:
		self.codecData = audioCodecData{
			channelLayout: self.ChannelLayout,
			sampleFormat:  self.SampleFormat,
			sampleRate:    self.SampleRate,
			codecId:       ff.codecCtx.codec_id,
			extradata:     extradata,
		}
	}

	return
}

func (self *AudioEncoder) prepare() (err error) {
	ff := &self.ff.ff

	if ff.frame == nil {
		if err = self.Setup(); err != nil {
			return
		}
	}

	return
}

func (self *AudioEncoder) CodecData() (codec av.AudioCodecData, err error) {
	if err = self.prepare(); err != nil {
		return
	}
	codec = self.codecData
	return
}

// encodeOne sends one frame and returns the packets the encoder has ready.
func (self *AudioEncoder) encodeOne(frame av.AudioFrame) (pkts [][]byte, err error) {
	if err = self.prepare(); err != nil {
		return
	}

	ff := &self.ff.ff
	if err = audioFrameAssignToFF(frame, ff.frame); err != nil {
		return
	}
	ff.frame.pts = C.int64_t(self.pts)
	self.pts += int64(frame.SampleCount)
	ret := C.avcodec_send_frame(ff.codecCtx, ff.frame)
	C.av_frame_unref(ff.frame)
	if ret < 0 {
		err = averror("avcodec_send_frame", ret)
		return
	}

	cpkt := C.av_packet_alloc()
	defer C.av_packet_free(&cpkt)
	for {
		ret = C.avcodec_receive_packet(ff.codecCtx, cpkt)
		if C.ff_is_eagain(ret) != 0 || C.ff_is_eof(ret) != 0 {
			return
		}
		if ret < 0 {
			err = averror("avcodec_receive_packet", ret)
			return
		}
		pkt := C.GoBytes(unsafe.Pointer(cpkt.data), cpkt.size)
		C.av_packet_unref(cpkt)
		pkts = append(pkts, pkt)
		if debug {
			fmt.Println("ffmpeg: Encode", frame.SampleCount, frame.SampleRate, frame.ChannelLayout, frame.SampleFormat, "len", len(pkt))
		}
	}
}

func (self *AudioEncoder) resample(in av.AudioFrame) (out av.AudioFrame, err error) {
	if self.resampler == nil {
		self.resampler = &Resampler{
			OutSampleFormat:  self.SampleFormat,
			OutSampleRate:    self.SampleRate,
			OutChannelLayout: self.ChannelLayout,
		}
	}
	if out, err = self.resampler.Resample(in); err != nil {
		return
	}
	return
}

// Encode encodes a frame of any format and returns the packets ready so
// far: encoders such as AAC hold back a few frames.
func (self *AudioEncoder) Encode(frame av.AudioFrame) (pkts [][]byte, err error) {
	var out [][]byte

	if err = self.prepare(); err != nil {
		return
	}
	if frame.SampleFormat != self.SampleFormat || frame.ChannelLayout != self.ChannelLayout || frame.SampleRate != self.SampleRate {
		if frame, err = self.resample(frame); err != nil {
			return
		}
	}

	if self.FrameSampleCount != 0 {
		if self.framebuf.SampleCount == 0 {
			self.framebuf = frame
		} else {
			self.framebuf = self.framebuf.Concat(frame)
		}
		for self.framebuf.SampleCount >= self.FrameSampleCount {
			frame := self.framebuf.Slice(0, self.FrameSampleCount)
			if out, err = self.encodeOne(frame); err != nil {
				return
			}
			pkts = append(pkts, out...)
			self.framebuf = self.framebuf.Slice(self.FrameSampleCount, self.framebuf.SampleCount)
		}
	} else if frame.SampleCount > 0 {
		if out, err = self.encodeOne(frame); err != nil {
			return
		}
		pkts = append(pkts, out...)
	}

	return
}

// Close frees the encoder.
func (self *AudioEncoder) Close() {
	freeFFCtx(self.ff)
	if self.resampler != nil {
		self.resampler.Close()
		self.resampler = nil
	}
}

// audioFrameAssignToAV copies a decoded frame to Go memory.
func audioFrameAssignToAV(f *C.AVFrame, frame *av.AudioFrame) {
	frame.SampleFormat = sampleFormatFF2AV(int32(f.format))
	frame.ChannelLayout = channelLayoutFF2AV(C.ff_frame_layout(f))
	frame.SampleRate = int(f.sample_rate)
	frame.SampleCount = int(f.nb_samples)
	// The channel count of the frame, not of the layout, which may
	// hold channels av.ChannelLayout has no bit for.
	ch := int(C.ff_frame_channels(f))
	n, bps := 1, frame.SampleFormat.BytesPerSample()*ch
	if frame.SampleFormat.IsPlanar() {
		n, bps = ch, frame.SampleFormat.BytesPerSample()
	}
	data := unsafe.Slice(f.extended_data, n)
	frame.Data = make([][]byte, n)
	for i := range frame.Data {
		frame.Data[i] = C.GoBytes(unsafe.Pointer(data[i]), C.int(frame.SampleCount*bps))
	}
}

// audioFrameAssignToFF copies frame into buffers that f allocates.
func audioFrameAssignToFF(frame av.AudioFrame, f *C.AVFrame) error {
	f.format = C.int(sampleFormatAV2FF(frame.SampleFormat))
	C.ff_set_frame_layout(f, channelLayoutAV2FF(frame.ChannelLayout))
	f.sample_rate = C.int(frame.SampleRate)
	f.nb_samples = C.int(frame.SampleCount)
	n, bps := planes(frame.SampleFormat, frame.ChannelLayout)
	if len(frame.Data) < n {
		return fmt.Errorf("ffmpeg: encode: %d data planes, %v %v needs %d", len(frame.Data), frame.SampleFormat, frame.ChannelLayout, n)
	}
	if ret := C.av_frame_get_buffer(f, 0); ret < 0 {
		return averror("av_frame_get_buffer", ret)
	}
	data := unsafe.Slice(f.extended_data, n)
	size := frame.SampleCount * bps
	for i := 0; i < n; i++ {
		if len(frame.Data[i]) < size {
			C.av_frame_unref(f)
			return fmt.Errorf("ffmpeg: encode: plane %d has %d bytes for %d samples", i, len(frame.Data[i]), frame.SampleCount)
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(data[i])), size), frame.Data[i])
	}
	return nil
}

func channelLayoutFF2AV(layout C.uint64_t) (channelLayout av.ChannelLayout) {
	if layout&C.AV_CH_FRONT_CENTER != 0 {
		channelLayout |= av.CH_FRONT_CENTER
	}
	if layout&C.AV_CH_FRONT_LEFT != 0 {
		channelLayout |= av.CH_FRONT_LEFT
	}
	if layout&C.AV_CH_FRONT_RIGHT != 0 {
		channelLayout |= av.CH_FRONT_RIGHT
	}
	if layout&C.AV_CH_BACK_CENTER != 0 {
		channelLayout |= av.CH_BACK_CENTER
	}
	if layout&C.AV_CH_BACK_LEFT != 0 {
		channelLayout |= av.CH_BACK_LEFT
	}
	if layout&C.AV_CH_BACK_RIGHT != 0 {
		channelLayout |= av.CH_BACK_RIGHT
	}
	if layout&C.AV_CH_SIDE_LEFT != 0 {
		channelLayout |= av.CH_SIDE_LEFT
	}
	if layout&C.AV_CH_SIDE_RIGHT != 0 {
		channelLayout |= av.CH_SIDE_RIGHT
	}
	if layout&C.AV_CH_LOW_FREQUENCY != 0 {
		channelLayout |= av.CH_LOW_FREQ
	}
	return
}

func channelLayoutAV2FF(channelLayout av.ChannelLayout) (layout C.uint64_t) {
	if channelLayout&av.CH_FRONT_CENTER != 0 {
		layout |= C.AV_CH_FRONT_CENTER
	}
	if channelLayout&av.CH_FRONT_LEFT != 0 {
		layout |= C.AV_CH_FRONT_LEFT
	}
	if channelLayout&av.CH_FRONT_RIGHT != 0 {
		layout |= C.AV_CH_FRONT_RIGHT
	}
	if channelLayout&av.CH_BACK_CENTER != 0 {
		layout |= C.AV_CH_BACK_CENTER
	}
	if channelLayout&av.CH_BACK_LEFT != 0 {
		layout |= C.AV_CH_BACK_LEFT
	}
	if channelLayout&av.CH_BACK_RIGHT != 0 {
		layout |= C.AV_CH_BACK_RIGHT
	}
	if channelLayout&av.CH_SIDE_LEFT != 0 {
		layout |= C.AV_CH_SIDE_LEFT
	}
	if channelLayout&av.CH_SIDE_RIGHT != 0 {
		layout |= C.AV_CH_SIDE_RIGHT
	}
	if channelLayout&av.CH_LOW_FREQ != 0 {
		layout |= C.AV_CH_LOW_FREQUENCY
	}
	return
}

// AudioDecoder decodes audio packets into frames. It is not safe for
// concurrent use.
type AudioDecoder struct {
	ff            *ffctx
	ChannelLayout av.ChannelLayout
	SampleFormat  av.SampleFormat
	SampleRate    int
	Extradata     []byte
}

// Setup opens the decoder; NewAudioDecoder calls it.
func (self *AudioDecoder) Setup() (err error) {
	ff := &self.ff.ff

	ff.frame = C.av_frame_alloc()

	if err = self.ff.setExtradata(self.Extradata); err != nil {
		return
	}
	if debug {
		fmt.Println("ffmpeg: Decoder.Setup Extradata.len", len(self.Extradata))
	}

	ff.codecCtx.sample_rate = C.int(self.SampleRate)
	if self.ChannelLayout != 0 {
		C.ff_set_ctx_layout(ff.codecCtx, channelLayoutAV2FF(self.ChannelLayout))
	}
	if ret := C.ff_open(ff); ret < 0 {
		err = averror("decoder: avcodec_open2", ret)
		return
	}
	self.SampleFormat = sampleFormatFF2AV(ff.codecCtx.sample_fmt)
	if layout := channelLayoutFF2AV(C.ff_ctx_layout(ff.codecCtx)); layout != 0 {
		self.ChannelLayout = layout
	}
	if self.SampleRate == 0 {
		self.SampleRate = int(ff.codecCtx.sample_rate)
	}

	return
}

// Decode decodes one packet. gotframe is false while the decoder needs
// more packets.
func (self *AudioDecoder) Decode(pkt []byte) (gotframe bool, frame av.AudioFrame, err error) {
	if len(pkt) == 0 {
		return
	}
	ff := &self.ff.ff

	ret := C.ff_decode(ff.codecCtx, ff.frame, unsafe.Pointer(&pkt[0]), C.int(len(pkt)))
	if ret < 0 {
		err = averror("decode audio", ret)
		return
	}

	if ret > 0 {
		gotframe = true
		audioFrameAssignToAV(ff.frame, &frame)
		C.av_frame_unref(ff.frame)
		if frame.SampleRate == 0 {
			frame.SampleRate = self.SampleRate
		}

		if debug {
			fmt.Println("ffmpeg: Decode", frame.SampleCount, frame.SampleRate, frame.ChannelLayout, frame.SampleFormat)
		}
	}

	return
}

// Close frees the decoder.
func (self *AudioDecoder) Close() {
	freeFFCtx(self.ff)
}

func NewAudioEncoderByCodecType(typ av.CodecType) (enc *AudioEncoder, err error) {
	var id uint32

	switch typ {
	case av.AAC:
		id = C.AV_CODEC_ID_AAC

	default:
		err = fmt.Errorf("ffmpeg: cannot find encoder codecType=%d", typ)
		return
	}

	codec := C.avcodec_find_encoder(id)
	if codec == nil || C.avcodec_get_type(id) != C.AVMEDIA_TYPE_AUDIO {
		err = fmt.Errorf("ffmpeg: cannot find audio encoder codecId=%d", id)
		return
	}

	_enc := &AudioEncoder{}
	if _enc.ff, err = newFFCtxByCodec(codec); err != nil {
		return
	}
	enc = _enc
	return
}

func NewAudioEncoderByName(name string) (enc *AudioEncoder, err error) {
	_enc := &AudioEncoder{}

	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	codec := C.avcodec_find_encoder_by_name(cname)
	if codec == nil || C.avcodec_get_type(codec.id) != C.AVMEDIA_TYPE_AUDIO {
		err = fmt.Errorf("ffmpeg: cannot find audio encoder name=%s", name)
		return
	}

	if _enc.ff, err = newFFCtxByCodec(codec); err != nil {
		return
	}
	enc = _enc
	return
}

func NewAudioDecoder(codec av.AudioCodecData) (dec *AudioDecoder, err error) {
	_dec := &AudioDecoder{}
	var id uint32

	switch codec.Type() {
	case av.AAC:
		if aaccodec, ok := codec.(aacparser.CodecData); ok {
			_dec.Extradata = aaccodec.MPEG4AudioConfigBytes()
			id = C.AV_CODEC_ID_AAC
		} else {
			err = fmt.Errorf("ffmpeg: aac CodecData must be aacparser.CodecData")
			return
		}

	case av.SPEEX:
		id = C.AV_CODEC_ID_SPEEX

	case av.PCM_MULAW:
		id = C.AV_CODEC_ID_PCM_MULAW

	case av.PCM_ALAW:
		id = C.AV_CODEC_ID_PCM_ALAW

	default:
		if ffcodec, ok := codec.(audioCodecData); ok {
			_dec.Extradata = ffcodec.extradata
			id = ffcodec.codecId
		} else {
			err = fmt.Errorf("ffmpeg: invalid CodecData for ffmpeg to decode")
			return
		}
	}

	c := C.avcodec_find_decoder(id)
	if c == nil || C.avcodec_get_type(c.id) != C.AVMEDIA_TYPE_AUDIO {
		err = fmt.Errorf("ffmpeg: cannot find audio decoder id=%d", id)
		return
	}

	if _dec.ff, err = newFFCtxByCodec(c); err != nil {
		return
	}

	_dec.SampleFormat = codec.SampleFormat()
	_dec.SampleRate = codec.SampleRate()
	_dec.ChannelLayout = codec.ChannelLayout()
	if err = _dec.Setup(); err != nil {
		return
	}

	dec = _dec
	return
}

type audioCodecData struct {
	codecId       uint32
	sampleFormat  av.SampleFormat
	channelLayout av.ChannelLayout
	sampleRate    int
	extradata     []byte
}

func (self audioCodecData) Type() av.CodecType {
	return av.MakeAudioCodecType(self.codecId)
}

func (self audioCodecData) SampleRate() int {
	return self.sampleRate
}

func (self audioCodecData) SampleFormat() av.SampleFormat {
	return self.sampleFormat
}

func (self audioCodecData) ChannelLayout() av.ChannelLayout {
	return self.channelLayout
}

func (self audioCodecData) PacketDuration(data []byte) (dur time.Duration, err error) {
	// TODO: implement it: ffmpeg get_audio_frame_duration
	err = fmt.Errorf("ffmpeg: cannot get packet duration")
	return
}

func AudioCodecHandler(h *avutil.RegisterHandler) {
	h.AudioDecoder = func(codec av.AudioCodecData) (av.AudioDecoder, error) {
		if dec, err := NewAudioDecoder(codec); err != nil {
			return nil, nil
		} else {
			return dec, err
		}
	}

	h.AudioEncoder = func(typ av.CodecType) (av.AudioEncoder, error) {
		if enc, err := NewAudioEncoderByCodecType(typ); err != nil {
			return nil, nil
		} else {
			return enc, err
		}
	}
}
