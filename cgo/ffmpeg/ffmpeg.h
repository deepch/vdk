#include <libavcodec/avcodec.h>
#include <libavutil/avutil.h>
#include <libavutil/channel_layout.h>
#include <libavutil/opt.h>
#include <libavutil/pixdesc.h>
#include <libswresample/swresample.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

// FFmpeg 4.0 (libavcodec 58) is the oldest supported release: it has the
// send/receive API and needs no registration.
#if LIBAVCODEC_VERSION_MAJOR < 58
#error "cgo/ffmpeg needs FFmpeg 4.0 or newer (libavcodec 58)"
#endif

// AVChannelLayout replaced the uint64 channel masks in FFmpeg 5.1; the
// masks were removed in FFmpeg 7.
#if LIBAVUTIL_VERSION_INT >= AV_VERSION_INT(57, 24, 100)
#define FF_HAS_CH_LAYOUT 1
#endif

// FFmpeg 7.1 replaced AVCodec.sample_fmts with avcodec_get_supported_config.
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(61, 13, 100)
#define FF_HAS_SUPPORTED_CONFIG 1
#endif

#define FF_PROFILE_NONE (-99) // FF_PROFILE_UNKNOWN, AV_PROFILE_UNKNOWN

typedef struct {
	const AVCodec *codec;
	AVCodecContext *codecCtx;
	AVFrame *frame;
	AVDictionary *options;
	int profile;
} FFCtx;

// ff_profile_name_to_int looks name up in the profiles of the codec, or
// of the codec ID when the codec lists none (as the native AAC encoder).
static inline int ff_profile_name_to_int(const AVCodec *codec, const char *name) {
	const AVProfile *p = codec->profiles;
	const AVCodecDescriptor *d;
	if (p == NULL && (d = avcodec_descriptor_get(codec->id)) != NULL)
		p = d->profiles;
	for (; p != NULL && p->profile != FF_PROFILE_NONE; p++)
		if (!strcasecmp(p->name, name))
			return p->profile;
	return FF_PROFILE_NONE;
}

static inline void ff_ctx_free(FFCtx *ff) {
	av_frame_free(&ff->frame);
	avcodec_free_context(&ff->codecCtx);
	av_dict_free(&ff->options);
}

// ff_set_extradata copies extradata into the codec context, which owns
// and frees it.
static inline int ff_set_extradata(AVCodecContext *ctx, const void *data, int size) {
	av_freep(&ctx->extradata);
	ctx->extradata_size = 0;
	if (size <= 0)
		return 0;
	ctx->extradata = av_mallocz(size + AV_INPUT_BUFFER_PADDING_SIZE);
	if (!ctx->extradata)
		return AVERROR(ENOMEM);
	memcpy(ctx->extradata, data, size);
	ctx->extradata_size = size;
	return 0;
}

// ff_open opens the codec with a copy of opts, so that the options stay
// readable after the codec takes the ones it knows.
static inline int ff_open(FFCtx *ff) {
	AVDictionary *opts = NULL;
	int ret;
	av_dict_copy(&opts, ff->options, 0);
	ret = avcodec_open2(ff->codecCtx, ff->codec, &opts);
	av_dict_free(&opts);
	return ret;
}

// ff_send_packet feeds one packet; data == NULL starts draining.
// avcodec_send_packet copies data that is not reference counted, so data
// may point to Go memory.
static inline int ff_send_packet(AVCodecContext *ctx, void *data, int size) {
	AVPacket *pkt;
	int ret;
	if (data == NULL)
		return avcodec_send_packet(ctx, NULL);
	pkt = av_packet_alloc();
	if (!pkt)
		return AVERROR(ENOMEM);
	pkt->data = data;
	pkt->size = size;
	ret = avcodec_send_packet(ctx, pkt);
	av_packet_free(&pkt);
	return ret;
}

// ff_decode sends one packet and receives one frame into frame. It
// returns 1 with a frame, 0 when the decoder needs more input, or an
// error. A decoder that still holds a frame gives it first and takes the
// packet after.
static inline int ff_decode(AVCodecContext *ctx, AVFrame *frame, void *data, int size) {
	int got = 0;
	int ret = ff_send_packet(ctx, data, size);
	if (ret == AVERROR(EAGAIN)) {
		if ((ret = avcodec_receive_frame(ctx, frame)) < 0)
			return ret;
		got = 1;
		ret = ff_send_packet(ctx, data, size);
	}
	if (ret < 0 && ret != AVERROR_EOF)
		return ret;
	if (got)
		return 1;
	ret = avcodec_receive_frame(ctx, frame);
	if (ret == AVERROR(EAGAIN) || ret == AVERROR_EOF)
		return 0;
	if (ret < 0)
		return ret;
	return 1;
}

static inline int ff_is_eagain(int ret) { return ret == AVERROR(EAGAIN); }
static inline int ff_is_eof(int ret) { return ret == AVERROR_EOF; }

static inline int ff_default_sample_fmt(AVCodecContext *ctx, const AVCodec *codec) {
	const enum AVSampleFormat *fmts = NULL;
#ifdef FF_HAS_SUPPORTED_CONFIG
	if (avcodec_get_supported_config(ctx, codec, AV_CODEC_CONFIG_SAMPLE_FORMAT, 0, (const void **)&fmts, NULL) < 0)
		fmts = NULL;
#else
	fmts = codec->sample_fmts;
#endif
	if (fmts == NULL || fmts[0] == AV_SAMPLE_FMT_NONE)
		return AV_SAMPLE_FMT_NONE;
	return fmts[0];
}

// ff_default_mask is the usual layout for n channels.
static inline uint64_t ff_default_mask(int n) {
#ifdef FF_HAS_CH_LAYOUT
	AVChannelLayout l;
	uint64_t mask = 0;
	av_channel_layout_default(&l, n);
	if (l.order == AV_CHANNEL_ORDER_NATIVE)
		mask = l.u.mask;
	av_channel_layout_uninit(&l);
	return mask;
#else
	return av_get_default_channel_layout(n);
#endif
}

static inline uint64_t ff_ctx_layout(AVCodecContext *ctx) {
#ifdef FF_HAS_CH_LAYOUT
	if (ctx->ch_layout.order == AV_CHANNEL_ORDER_NATIVE)
		return ctx->ch_layout.u.mask;
	return ff_default_mask(ctx->ch_layout.nb_channels);
#else
	if (ctx->channel_layout)
		return ctx->channel_layout;
	return ff_default_mask(ctx->channels);
#endif
}

static inline void ff_set_ctx_layout(AVCodecContext *ctx, uint64_t mask) {
#ifdef FF_HAS_CH_LAYOUT
	av_channel_layout_uninit(&ctx->ch_layout);
	av_channel_layout_from_mask(&ctx->ch_layout, mask);
#else
	ctx->channel_layout = mask;
	ctx->channels = av_get_channel_layout_nb_channels(mask);
#endif
}

static inline int ff_frame_channels(AVFrame *f) {
#ifdef FF_HAS_CH_LAYOUT
	return f->ch_layout.nb_channels;
#else
	return f->channels;
#endif
}

static inline uint64_t ff_frame_layout(AVFrame *f) {
#ifdef FF_HAS_CH_LAYOUT
	if (f->ch_layout.order == AV_CHANNEL_ORDER_NATIVE)
		return f->ch_layout.u.mask;
	return ff_default_mask(f->ch_layout.nb_channels);
#else
	if (f->channel_layout)
		return f->channel_layout;
	return ff_default_mask(f->channels);
#endif
}

static inline void ff_set_frame_layout(AVFrame *f, uint64_t mask) {
#ifdef FF_HAS_CH_LAYOUT
	av_channel_layout_uninit(&f->ch_layout);
	av_channel_layout_from_mask(&f->ch_layout, mask);
#else
	f->channel_layout = mask;
	f->channels = av_get_channel_layout_nb_channels(mask);
#endif
}

static inline SwrContext *ff_swr_new(uint64_t in_layout, int in_fmt, int in_rate, uint64_t out_layout, int out_fmt, int out_rate) {
	SwrContext *swr = NULL;
#ifdef FF_HAS_CH_LAYOUT
	AVChannelLayout in, out;
	av_channel_layout_from_mask(&in, in_layout);
	av_channel_layout_from_mask(&out, out_layout);
	if (swr_alloc_set_opts2(&swr, &out, out_fmt, out_rate, &in, in_fmt, in_rate, 0, NULL) < 0)
		swr = NULL;
	av_channel_layout_uninit(&in);
	av_channel_layout_uninit(&out);
#else
	swr = swr_alloc_set_opts(NULL, out_layout, out_fmt, out_rate, in_layout, in_fmt, in_rate, 0, NULL);
#endif
	if (swr && swr_init(swr) < 0)
		swr_free(&swr);
	return swr;
}

static inline int ff_swr_convert(SwrContext *swr, uint8_t **out, int out_count, uint8_t **in, int in_count) {
	return swr_convert(swr, out, out_count, (const uint8_t **)in, in_count);
}
