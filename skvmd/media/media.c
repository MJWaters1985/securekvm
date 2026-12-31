// SPDX-License-Identifier: GPL-2.0-only

//go:build arm64

/*
 * Capture (V4L2 mmap, NV12) + hardware H.264 encode (Rockchip MPP).
 *
 * The encoder reads a picture where the capture put it (V4L2 EXPBUF ->
 * mpp_buffer_import). Its height must then be a multiple of 16, as at 1440
 * and 2160 lines. Other pictures, such as 1080 lines, are copied into an MPP
 * buffer with the missing lines. So are all if the encoder refuses the
 * capture's buffers.
 */
#include "media.h"

#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>

#include <linux/videodev2.h>
#include <rockchip/rk_mpi.h>

/* Capture buffers. The driver keeps two and one is being encoded. The others
 * last for a pause of about 100 ms at 60 Hz, when the system is busy. */
#define NBUF 8
#define ALIGN16(x) (((x) + 15) & ~15)

/* The encoder failed on a capture buffer: copy from now on. */
static int no_direct;

struct skvm_media {
	int fd;
	int mplane;
	enum v4l2_buf_type type;
	int nbuf;
	void *map[NBUF];
	size_t maplen[NBUF];
	int dmafd[NBUF];	/* direct: the capture buffers, for the encoder */
	MppBuffer in_buf[NBUF];
	int direct;		/* the encoder reads the capture buffers */
	int streaming;

	int width, height, bpl;
	int hstride, vstride;

	MppCtx ctx;
	MppApi *mpi;
	MppBufferGroup grp;
	MppBuffer frame_buf;
	MppEncCfg cfg;

	uint8_t *out;
	size_t out_cap;
	char err[256];
};

static void set_err(char *buf, int len, const char *fmt, ...)
{
	va_list ap;

	if (!buf || len <= 0)
		return;
	va_start(ap, fmt);
	vsnprintf(buf, (size_t)len, fmt, ap);
	va_end(ap);
}

static int xioctl(int fd, unsigned long req, void *arg)
{
	int r;

	do {
		r = ioctl(fd, req, arg);
	} while (r < 0 && errno == EINTR);
	return r;
}

static int capture_open(skvm_media *m, const char *dev, char *eb, int el)
{
	struct v4l2_capability cap;
	struct v4l2_format fmt;
	struct v4l2_requestbuffers req;
	unsigned int caps;
	unsigned int pixfmt;
	int i;

	m->fd = open(dev, O_RDWR | O_NONBLOCK | O_CLOEXEC);
	if (m->fd < 0) {
		set_err(eb, el, "open %s: %s", dev, strerror(errno));
		return -1;
	}

	memset(&cap, 0, sizeof(cap));
	if (xioctl(m->fd, VIDIOC_QUERYCAP, &cap) < 0) {
		set_err(eb, el, "QUERYCAP: %s", strerror(errno));
		return -1;
	}
	caps = (cap.capabilities & V4L2_CAP_DEVICE_CAPS) ? cap.device_caps : cap.capabilities;
	if (!(caps & V4L2_CAP_STREAMING)) {
		set_err(eb, el, "%s: no streaming support", dev);
		return -1;
	}
	if (caps & V4L2_CAP_VIDEO_CAPTURE_MPLANE) {
		m->mplane = 1;
		m->type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
	} else if (caps & V4L2_CAP_VIDEO_CAPTURE) {
		m->type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	} else {
		set_err(eb, el, "%s: not a capture device", dev);
		return -1;
	}

	memset(&fmt, 0, sizeof(fmt));
	fmt.type = m->type;
	if (m->mplane) {
		fmt.fmt.pix_mp.width = (unsigned int)m->width;
		fmt.fmt.pix_mp.height = (unsigned int)m->height;
		fmt.fmt.pix_mp.pixelformat = V4L2_PIX_FMT_NV12;
		fmt.fmt.pix_mp.field = V4L2_FIELD_NONE;
		fmt.fmt.pix_mp.num_planes = 1;
	} else {
		fmt.fmt.pix.width = (unsigned int)m->width;
		fmt.fmt.pix.height = (unsigned int)m->height;
		fmt.fmt.pix.pixelformat = V4L2_PIX_FMT_NV12;
		fmt.fmt.pix.field = V4L2_FIELD_NONE;
	}
	if (xioctl(m->fd, VIDIOC_S_FMT, &fmt) < 0) {
		set_err(eb, el, "S_FMT: %s", strerror(errno));
		return -1;
	}
	if (m->mplane) {
		if (fmt.fmt.pix_mp.num_planes != 1) {
			set_err(eb, el, "NV12 with %u planes is not supported", fmt.fmt.pix_mp.num_planes);
			return -1;
		}
		pixfmt = fmt.fmt.pix_mp.pixelformat;
		m->bpl = (int)fmt.fmt.pix_mp.plane_fmt[0].bytesperline;
		if ((int)fmt.fmt.pix_mp.width != m->width || (int)fmt.fmt.pix_mp.height != m->height)
			goto size_mismatch;
	} else {
		pixfmt = fmt.fmt.pix.pixelformat;
		m->bpl = (int)fmt.fmt.pix.bytesperline;
		if ((int)fmt.fmt.pix.width != m->width || (int)fmt.fmt.pix.height != m->height)
			goto size_mismatch;
	}
	if (pixfmt != V4L2_PIX_FMT_NV12) {
		set_err(eb, el, "driver did not accept NV12");
		return -1;
	}
	if (m->bpl < m->width)
		m->bpl = m->width;

	memset(&req, 0, sizeof(req));
	req.count = NBUF;
	req.type = m->type;
	req.memory = V4L2_MEMORY_MMAP;
	if (xioctl(m->fd, VIDIOC_REQBUFS, &req) < 0 || req.count < 2) {
		set_err(eb, el, "REQBUFS: %s", strerror(errno));
		return -1;
	}
	m->nbuf = req.count > NBUF ? NBUF : (int)req.count;

	for (i = 0; i < m->nbuf; i++) {
		struct v4l2_buffer b;
		struct v4l2_plane planes[VIDEO_MAX_PLANES];
		size_t len;
		off_t off;

		memset(&b, 0, sizeof(b));
		memset(planes, 0, sizeof(planes));
		b.type = m->type;
		b.memory = V4L2_MEMORY_MMAP;
		b.index = (unsigned int)i;
		if (m->mplane) {
			b.m.planes = planes;
			b.length = 1;
		}
		if (xioctl(m->fd, VIDIOC_QUERYBUF, &b) < 0) {
			set_err(eb, el, "QUERYBUF: %s", strerror(errno));
			return -1;
		}
		len = m->mplane ? planes[0].length : b.length;
		off = m->mplane ? (off_t)planes[0].m.mem_offset : (off_t)b.m.offset;
		m->map[i] = mmap(NULL, len, PROT_READ, MAP_SHARED, m->fd, off);
		if (m->map[i] == MAP_FAILED) {
			m->map[i] = NULL;
			set_err(eb, el, "mmap: %s", strerror(errno));
			return -1;
		}
		m->maplen[i] = len;
		if (len < (size_t)m->bpl * (size_t)m->height * 3 / 2) {
			set_err(eb, el, "capture buffer too small for NV12");
			return -1;
		}
		if (xioctl(m->fd, VIDIOC_QBUF, &b) < 0) {
			set_err(eb, el, "QBUF: %s", strerror(errno));
			return -1;
		}
	}

	if (xioctl(m->fd, VIDIOC_STREAMON, &m->type) < 0) {
		set_err(eb, el, "STREAMON: %s", strerror(errno));
		return -1;
	}
	m->streaming = 1;
	return 0;

size_mismatch:
	set_err(eb, el, "capture size differs from requested %dx%d (input resolution?)",
		m->width, m->height);
	return -1;
}

static void direct_close(skvm_media *m)
{
	int i;

	for (i = 0; i < NBUF; i++) {
		if (m->in_buf[i])
			mpp_buffer_put(m->in_buf[i]);
		m->in_buf[i] = NULL;
		if (m->dmafd[i] >= 0)
			close(m->dmafd[i]);
		m->dmafd[i] = -1;
	}
	m->direct = 0;
}

/* Gives the capture buffers to the encoder. Without it, pictures are copied. */
static void direct_open(skvm_media *m)
{
	int i;

	if (no_direct || m->bpl % 16 || m->height % 16)
		return;
	for (i = 0; i < m->nbuf; i++) {
		struct v4l2_exportbuffer e;
		MppBufferInfo info;

		memset(&e, 0, sizeof(e));
		e.type = m->type;
		e.index = (unsigned int)i;
		e.flags = O_RDONLY | O_CLOEXEC;
		if (m->maplen[i] < (size_t)m->bpl * (size_t)m->height * 3 / 2 ||
		    xioctl(m->fd, VIDIOC_EXPBUF, &e) < 0)
			goto fail;
		m->dmafd[i] = e.fd;
		memset(&info, 0, sizeof(info));
		info.type = MPP_BUFFER_TYPE_EXT_DMA;
		info.size = m->maplen[i];
		info.fd = e.fd;
		if (mpp_buffer_import(&m->in_buf[i], &info) || !m->in_buf[i])
			goto fail;
	}
	m->direct = 1;
	m->hstride = m->bpl;
	m->vstride = m->height;
	return;
fail:
	direct_close(m);
}

/* How many pictures from one key frame to the next: 2 to 20 seconds. On a
 * still screen, MPP may give a key frame nearly all the bits until the next
 * one, and it counts them in 1/16 bit in 32 bits, so up to 134 Mbit. Stay
 * below that. */
static int key_distance(int fps, int bps)
{
	long long n = 100000000LL * fps / bps;

	if (n > fps * 20LL)
		n = fps * 20LL;
	if (n < fps * 2LL)
		n = fps * 2LL;
	return (int)n;
}

static int encoder_open(skvm_media *m, int fps, int bps, char *eb, int el)
{
	MppPollType block = MPP_POLL_BLOCK;
	MppEncHeaderMode hm = MPP_ENC_HEADER_MODE_EACH_IDR;
	MppEncSeiMode sei = MPP_ENC_SEI_MODE_DISABLE;
	size_t frame_size;
	MPP_RET r;

	m->hstride = ALIGN16(m->width);
	m->vstride = ALIGN16(m->height);
	frame_size = (size_t)m->hstride * (size_t)m->vstride * 3 / 2;

	direct_open(m);
	if (!m->direct) {
		if (mpp_buffer_group_get_internal(&m->grp, MPP_BUFFER_TYPE_DRM | MPP_BUFFER_FLAGS_CACHABLE) ||
		    mpp_buffer_get(m->grp, &m->frame_buf, frame_size)) {
			set_err(eb, el, "MPP buffer allocation failed");
			return -1;
		}
		/* Zero once so the alignment padding below the picture is black, not noise. */
		memset(mpp_buffer_get_ptr(m->frame_buf), 0, frame_size);
		mpp_buffer_sync_end(m->frame_buf);
	}

	if (mpp_create(&m->ctx, &m->mpi)) {
		set_err(eb, el, "mpp_create failed");
		return -1;
	}
	m->mpi->control(m->ctx, MPP_SET_OUTPUT_TIMEOUT, &block);
	if (mpp_init(m->ctx, MPP_CTX_ENC, MPP_VIDEO_CodingAVC)) {
		set_err(eb, el, "mpp_init failed (no hardware encoder?)");
		return -1;
	}
	if (mpp_enc_cfg_init(&m->cfg) || m->mpi->control(m->ctx, MPP_ENC_GET_CFG, m->cfg)) {
		set_err(eb, el, "encoder config init failed");
		return -1;
	}

	mpp_enc_cfg_set_s32(m->cfg, "prep:width", m->width);
	mpp_enc_cfg_set_s32(m->cfg, "prep:height", m->height);
	mpp_enc_cfg_set_s32(m->cfg, "prep:hor_stride", m->hstride);
	mpp_enc_cfg_set_s32(m->cfg, "prep:ver_stride", m->vstride);
	mpp_enc_cfg_set_s32(m->cfg, "prep:format", MPP_FMT_YUV420SP);

	mpp_enc_cfg_set_s32(m->cfg, "rc:mode", MPP_ENC_RC_MODE_CBR);
	mpp_enc_cfg_set_s32(m->cfg, "rc:bps_target", bps);
	mpp_enc_cfg_set_s32(m->cfg, "rc:bps_max", bps / 16 * 17);
	mpp_enc_cfg_set_s32(m->cfg, "rc:bps_min", bps / 16 * 15);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_in_flex", 0);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_in_num", fps);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_in_denom", 1);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_out_flex", 0);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_out_num", fps);
	mpp_enc_cfg_set_s32(m->cfg, "rc:fps_out_denom", 1);
	/* A key frame is many times larger than other pictures, and the video
	 * stutters if it takes longer to send than a picture lasts. So few are
	 * made: the stream asks for one when a viewer connects or lost too much.
	 * And they stay small: on a still screen, the rate control would spend
	 * over 1 MB on one at 3840x2160, for a difference that nobody sees. The
	 * pictures after it add the last details. */
	mpp_enc_cfg_set_s32(m->cfg, "rc:gop", key_distance(fps, bps));
	mpp_enc_cfg_set_s32(m->cfg, "rc:max_i_prop", 10);
	mpp_enc_cfg_set_s32(m->cfg, "rc:qp_min", 20);
	mpp_enc_cfg_set_s32(m->cfg, "rc:qp_min_i", 26);

	/* Constrained Baseline (no CABAC, no 8x8 transform): every WebRTC
	 * browser decodes it. Level 4.2 covers up to 1080p60 (8704 macroblocks
	 * per frame); larger inputs need 5.1 (up to 4096x2304 at 30). */
	mpp_enc_cfg_set_s32(m->cfg, "codec:type", MPP_VIDEO_CodingAVC);
	mpp_enc_cfg_set_s32(m->cfg, "h264:profile", 66);
	mpp_enc_cfg_set_s32(m->cfg, "h264:level",
			    (m->hstride / 16) * (m->vstride / 16) > 8704 ? 51 : 42);
	mpp_enc_cfg_set_s32(m->cfg, "h264:cabac_en", 0);
	mpp_enc_cfg_set_s32(m->cfg, "h264:trans8x8", 0);

	r = m->mpi->control(m->ctx, MPP_ENC_SET_CFG, m->cfg);
	if (r) {
		set_err(eb, el, "MPP_ENC_SET_CFG failed: %d", r);
		return -1;
	}
	/* SPS/PPS in front of every IDR so a new viewer can start at any IDR. */
	m->mpi->control(m->ctx, MPP_ENC_SET_HEADER_MODE, &hm);
	m->mpi->control(m->ctx, MPP_ENC_SET_SEI_CFG, &sei);
	return 0;
}

skvm_media *skvm_media_open(const char *dev, int width, int height, int fps,
			    int bitrate_bps, char *errbuf, int errlen)
{
	skvm_media *m;
	int i;

	if (width < 64 || height < 64 || width > 4096 || height > 4096 || (width & 1) || (height & 1) ||
	    fps < 1 || fps > 120 || bitrate_bps < 100000) {
		set_err(errbuf, errlen, "invalid capture parameters");
		return NULL;
	}
	m = calloc(1, sizeof(*m));
	if (!m) {
		set_err(errbuf, errlen, "out of memory");
		return NULL;
	}
	m->fd = -1;
	for (i = 0; i < NBUF; i++)
		m->dmafd[i] = -1;
	m->width = width;
	m->height = height;
	if (capture_open(m, dev, errbuf, errlen) || encoder_open(m, fps, bitrate_bps, errbuf, errlen)) {
		skvm_media_close(m);
		return NULL;
	}
	return m;
}

static void copy_frame(skvm_media *m, const uint8_t *src)
{
	uint8_t *dst = mpp_buffer_get_ptr(m->frame_buf);
	const uint8_t *src_uv = src + (size_t)m->bpl * (size_t)m->height;
	uint8_t *dst_uv = dst + (size_t)m->hstride * (size_t)m->vstride;
	int y;

	for (y = 0; y < m->height; y++)
		memcpy(dst + (size_t)y * (size_t)m->hstride, src + (size_t)y * (size_t)m->bpl, (size_t)m->width);
	for (y = 0; y < m->height / 2; y++)
		memcpy(dst_uv + (size_t)y * (size_t)m->hstride, src_uv + (size_t)y * (size_t)m->bpl, (size_t)m->width);
	mpp_buffer_sync_end(m->frame_buf);
}

static int append_out(skvm_media *m, size_t *pos, const void *p, size_t n)
{
	if (*pos + n > m->out_cap) {
		size_t cap = m->out_cap ? m->out_cap : 256 * 1024;
		uint8_t *nb;

		while (cap < *pos + n)
			cap *= 2;
		nb = realloc(m->out, cap);
		if (!nb)
			return -1;
		m->out = nb;
		m->out_cap = cap;
	}
	memcpy(m->out + *pos, p, n);
	*pos += n;
	return 0;
}

struct captured {
	struct v4l2_buffer b;
	struct v4l2_plane planes[VIDEO_MAX_PLANES];
};

/* Returns 0 with a captured picture, 1 if there is none and -1 on error. */
static int dequeue(skvm_media *m, struct captured *c)
{
	memset(c, 0, sizeof(*c));
	c->b.type = m->type;
	c->b.memory = V4L2_MEMORY_MMAP;
	if (m->mplane) {
		c->b.m.planes = c->planes;
		c->b.length = 1;
	}
	if (xioctl(m->fd, VIDIOC_DQBUF, &c->b) < 0) {
		if (errno == EAGAIN)
			return 1;
		snprintf(m->err, sizeof(m->err), "DQBUF: %s", strerror(errno));
		return -1;
	}
	if (c->b.index >= (unsigned int)m->nbuf) {
		snprintf(m->err, sizeof(m->err), "DQBUF: bad index %u", c->b.index);
		return -1;
	}
	return 0;
}

static int requeue(skvm_media *m, struct captured *c)
{
	/* Only the hardware uses the picture: no CPU cache to keep in step. */
	if (m->direct)
		c->b.flags |= V4L2_BUF_FLAG_NO_CACHE_INVALIDATE | V4L2_BUF_FLAG_NO_CACHE_CLEAN;
	if (xioctl(m->fd, VIDIOC_QBUF, &c->b) < 0) {
		snprintf(m->err, sizeof(m->err), "QBUF: %s", strerror(errno));
		return -1;
	}
	return 0;
}

/* The newest picture that is ready. Older ones go back to the driver at once:
 * if copying and encoding take longer than a picture lasts, the driver would
 * run out of buffers. */
static int dequeue_newest(skvm_media *m, struct captured c[2], struct captured **newest)
{
	int cur = 0, i, r;

	r = dequeue(m, &c[cur]);
	for (i = 1; !r && i < m->nbuf; i++) {
		int next = dequeue(m, &c[!cur]);

		if (next < 0)
			return -1;
		if (next)
			break;
		if (c[!cur].b.flags & V4L2_BUF_FLAG_ERROR) {
			if (requeue(m, &c[!cur]))
				return -1;
			continue;
		}
		if (requeue(m, &c[cur]))
			return -1;
		cur = !cur;
	}
	*newest = &c[cur];
	return r;
}

/* Encodes the picture in buf into m->out. */
static int encode(skvm_media *m, MppBuffer buf, int force_idr, size_t *len, int *keyframe)
{
	MppFrame frame = NULL;
	MppPacket pkt = NULL;
	size_t pos = 0;
	int r, key = 0;

	if (force_idr)
		m->mpi->control(m->ctx, MPP_ENC_SET_IDR_FRAME, NULL);

	if (mpp_frame_init(&frame)) {
		snprintf(m->err, sizeof(m->err), "mpp_frame_init failed");
		return -1;
	}
	mpp_frame_set_width(frame, (RK_U32)m->width);
	mpp_frame_set_height(frame, (RK_U32)m->height);
	mpp_frame_set_hor_stride(frame, (RK_U32)m->hstride);
	mpp_frame_set_ver_stride(frame, (RK_U32)m->vstride);
	mpp_frame_set_fmt(frame, MPP_FMT_YUV420SP);
	mpp_frame_set_buffer(frame, buf);
	mpp_frame_set_eos(frame, 0);
	r = m->mpi->encode_put_frame(m->ctx, frame);
	mpp_frame_deinit(&frame);
	if (r) {
		snprintf(m->err, sizeof(m->err), "encode_put_frame: %d", r);
		return -1;
	}

	/* One access unit; with partitioned output it arrives in several packets. */
	for (;;) {
		MppMeta meta;
		RK_S32 intra = 0;
		int partition, eoi;

		pkt = NULL;
		r = m->mpi->encode_get_packet(m->ctx, &pkt);
		if (r || !pkt) {
			snprintf(m->err, sizeof(m->err), "encode_get_packet: %d", r);
			return -1;
		}
		if (append_out(m, &pos, mpp_packet_get_pos(pkt), mpp_packet_get_length(pkt))) {
			mpp_packet_deinit(&pkt);
			snprintf(m->err, sizeof(m->err), "out of memory");
			return -1;
		}
		meta = mpp_packet_get_meta(pkt);
		if (meta && !mpp_meta_get_s32(meta, KEY_OUTPUT_INTRA, &intra) && intra)
			key = 1;
		partition = mpp_packet_is_partition(pkt);
		eoi = mpp_packet_is_eoi(pkt);
		mpp_packet_deinit(&pkt);
		if (!partition || eoi)
			break;
	}
	*len = pos;
	*keyframe = key;
	return 0;
}

int skvm_media_next(skvm_media *m, int timeout_ms, int force_idr,
		    const uint8_t **data, size_t *len, int *keyframe)
{
	struct pollfd pfd = { .fd = m->fd, .events = POLLIN };
	struct captured c[2], *in;
	size_t used, need = (size_t)m->bpl * (size_t)m->height * 3 / 2;
	int r;

	r = poll(&pfd, 1, timeout_ms);
	if (r == 0)
		return 1;
	if (r < 0) {
		if (errno == EINTR)
			return 1;
		snprintf(m->err, sizeof(m->err), "poll: %s", strerror(errno));
		return -1;
	}

	r = dequeue_newest(m, c, &in);
	if (r)
		return r;
	used = m->mplane ? in->planes[0].bytesused : in->b.bytesused;
	if ((in->b.flags & V4L2_BUF_FLAG_ERROR) || (used && used < need))
		return requeue(m, in) ? -1 : 1; /* corrupt/short frame: skip it */

	if (m->direct) {
		/* The driver gets the buffer back when the encoder is done with it. */
		r = encode(m, m->in_buf[in->b.index], force_idr, len, keyframe);
		if (r) {
			size_t n = strlen(m->err);

			snprintf(m->err + n, sizeof(m->err) - n, " with a capture buffer, copying from now on");
			no_direct = 1;
			return -1;
		}
		if (requeue(m, in))
			return -1;
	} else {
		copy_frame(m, m->map[in->b.index]);
		if (requeue(m, in) || encode(m, m->frame_buf, force_idr, len, keyframe))
			return -1;
	}
	*data = m->out;
	return 0;
}

int skvm_media_direct(skvm_media *m)
{
	return m->direct;
}

const char *skvm_media_error(skvm_media *m)
{
	return m->err;
}

void skvm_media_close(skvm_media *m)
{
	int i;

	if (!m)
		return;
	if (m->streaming)
		xioctl(m->fd, VIDIOC_STREAMOFF, &m->type);
	for (i = 0; i < NBUF; i++)
		if (m->map[i])
			munmap(m->map[i], m->maplen[i]);
	if (m->ctx) {
		m->mpi->reset(m->ctx);
		mpp_destroy(m->ctx);
	}
	direct_close(m);
	if (m->fd >= 0)
		close(m->fd);
	if (m->cfg)
		mpp_enc_cfg_deinit(m->cfg);
	if (m->frame_buf)
		mpp_buffer_put(m->frame_buf);
	if (m->grp)
		mpp_buffer_group_put(m->grp);
	free(m->out);
	free(m);
}
