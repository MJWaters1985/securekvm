// SPDX-License-Identifier: GPL-2.0-only
/*
 * Capture (V4L2 mmap, NV12) + hardware H.264 encode (Rockchip MPP).
 *
 * Phase 1 copies each captured frame into an MPP buffer (stride-aligned for
 * the encoder). Zero-copy (V4L2 EXPBUF -> mpp_buffer_import) is a later
 * optimisation.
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

#include <linux/v4l2-subdev.h>
#include <linux/videodev2.h>
#include <rockchip/rk_mpi.h>

#define NBUF 4
#define ALIGN16(x) (((x) + 15) & ~15)

struct skvm_media {
	int fd;
	int mplane;
	enum v4l2_buf_type type;
	int nbuf;
	void *map[NBUF];
	size_t maplen[NBUF];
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

	if (mpp_buffer_group_get_internal(&m->grp, MPP_BUFFER_TYPE_DRM | MPP_BUFFER_FLAGS_CACHABLE) ||
	    mpp_buffer_get(m->grp, &m->frame_buf, frame_size)) {
		set_err(eb, el, "MPP buffer allocation failed");
		return -1;
	}
	/* Zero once so the alignment padding below the picture is black, not noise. */
	memset(mpp_buffer_get_ptr(m->frame_buf), 0, frame_size);
	mpp_buffer_sync_end(m->frame_buf);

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
	mpp_enc_cfg_set_s32(m->cfg, "rc:gop", fps * 2);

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

int skvm_query_input(const char *subdev, int *width, int *height, int *fps_mhz,
		     int *interlaced, char *errbuf, int errlen)
{
	struct v4l2_dv_timings t;
	const struct v4l2_bt_timings *bt = &t.bt;
	unsigned long long total;
	int fd;

	fd = open(subdev, O_RDWR | O_CLOEXEC);
	if (fd < 0) {
		set_err(errbuf, errlen, "open %s: %s", subdev, strerror(errno));
		return -1;
	}
	memset(&t, 0, sizeof(t));
	if (xioctl(fd, VIDIOC_SUBDEV_QUERY_DV_TIMINGS, &t) < 0) {
		set_err(errbuf, errlen, "no usable HDMI signal (%s)", strerror(errno));
		close(fd);
		return -1;
	}
	close(fd);
	total = (unsigned long long)V4L2_DV_BT_FRAME_WIDTH(bt) * V4L2_DV_BT_FRAME_HEIGHT(bt);
	if (t.type != V4L2_DV_BT_656_1120 || !bt->width || !bt->height || !total || !bt->pixelclock) {
		set_err(errbuf, errlen, "no usable HDMI signal");
		return -1;
	}
	*width = (int)bt->width;
	*height = (int)bt->height;
	*fps_mhz = (int)((bt->pixelclock * 1000ULL + total / 2) / total);
	*interlaced = bt->interlaced ? 1 : 0;
	return 0;
}

/*
 * On the RM1 (RV1126) the capture device is the ISP's main path. The ISP keeps
 * its own input and output size, which has to follow the HDMI input: set the
 * bridge's bus format and the new size on its sink pad, crop to all of it, and
 * pass YUV through to its source pad.
 */
int skvm_isp_setup(const char *isp, const char *bridge, const char *video, int width,
		   int height, char *errbuf, int errlen)
{
	enum { ISP_SINK = 0, ISP_SOURCE = 2 };
	struct v4l2_subdev_format in, out;
	struct v4l2_subdev_selection sel;
	struct v4l2_selection crop;
	int fd, ret = -1;

	fd = open(bridge, O_RDWR | O_CLOEXEC);
	if (fd < 0) {
		set_err(errbuf, errlen, "open %s: %s", bridge, strerror(errno));
		return -1;
	}
	memset(&in, 0, sizeof(in));
	in.which = V4L2_SUBDEV_FORMAT_ACTIVE;
	if (xioctl(fd, VIDIOC_SUBDEV_G_FMT, &in) < 0) {
		set_err(errbuf, errlen, "%s: G_FMT: %s", bridge, strerror(errno));
		close(fd);
		return -1;
	}
	close(fd);

	fd = open(isp, O_RDWR | O_CLOEXEC);
	if (fd < 0) {
		set_err(errbuf, errlen, "open %s: %s", isp, strerror(errno));
		return -1;
	}
	in.pad = ISP_SINK;
	in.format.width = (unsigned int)width;
	in.format.height = (unsigned int)height;
	in.format.field = V4L2_FIELD_NONE;
	if (xioctl(fd, VIDIOC_SUBDEV_S_FMT, &in) < 0) {
		set_err(errbuf, errlen, "ISP input %dx%d: %s", width, height, strerror(errno));
		goto done;
	}
	memset(&sel, 0, sizeof(sel));
	sel.which = V4L2_SUBDEV_FORMAT_ACTIVE;
	sel.pad = ISP_SINK;
	sel.target = V4L2_SEL_TGT_CROP;
	sel.r.width = (unsigned int)width;
	sel.r.height = (unsigned int)height;
	if (xioctl(fd, VIDIOC_SUBDEV_S_SELECTION, &sel) < 0) {
		set_err(errbuf, errlen, "ISP crop %dx%d: %s", width, height, strerror(errno));
		goto done;
	}
	memset(&out, 0, sizeof(out));
	out.which = V4L2_SUBDEV_FORMAT_ACTIVE;
	out.pad = ISP_SOURCE;
	out.format.code = MEDIA_BUS_FMT_YUYV8_2X8;
	out.format.width = (unsigned int)width;
	out.format.height = (unsigned int)height;
	/* the encoder's stream is limited range, as on the other boards */
	out.format.quantization = V4L2_QUANTIZATION_LIM_RANGE;
	if (xioctl(fd, VIDIOC_SUBDEV_S_FMT, &out) < 0) {
		set_err(errbuf, errlen, "ISP output %dx%d: %s", width, height, strerror(errno));
		goto done;
	}
	close(fd);

	/* The main path has its own crop. The driver shrinks it with the ISP's
	 * output but never grows it, and scales it to the capture size. */
	fd = open(video, O_RDWR | O_CLOEXEC);
	if (fd < 0) {
		set_err(errbuf, errlen, "open %s: %s", video, strerror(errno));
		return -1;
	}
	memset(&crop, 0, sizeof(crop));
	crop.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	crop.target = V4L2_SEL_TGT_CROP;
	crop.r.width = (unsigned int)width;
	crop.r.height = (unsigned int)height;
	if (xioctl(fd, VIDIOC_S_SELECTION, &crop) < 0) {
		set_err(errbuf, errlen, "capture crop %dx%d: %s", width, height, strerror(errno));
		goto done;
	}
	if (crop.r.width != (unsigned int)width || crop.r.height != (unsigned int)height) {
		set_err(errbuf, errlen, "capture crop %dx%d: driver chose %ux%u", width, height,
			crop.r.width, crop.r.height);
		goto done;
	}
	ret = 0;
done:
	close(fd);
	return ret;
}

skvm_media *skvm_media_open(const char *dev, int width, int height, int fps,
			    int bitrate_bps, char *errbuf, int errlen)
{
	skvm_media *m;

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
	m->width = width;
	m->height = height;
	if (capture_open(m, dev, errbuf, errlen) || encoder_open(m, fps, bitrate_bps, errbuf, errlen)) {
		skvm_media_close(m);
		return NULL;
	}
	return m;
}

static int copy_frame(skvm_media *m, const uint8_t *src, size_t used)
{
	uint8_t *dst = mpp_buffer_get_ptr(m->frame_buf);
	const uint8_t *src_uv = src + (size_t)m->bpl * (size_t)m->height;
	uint8_t *dst_uv = dst + (size_t)m->hstride * (size_t)m->vstride;
	int y;

	if (used && used < (size_t)m->bpl * (size_t)m->height * 3 / 2)
		return -1;
	for (y = 0; y < m->height; y++)
		memcpy(dst + (size_t)y * (size_t)m->hstride, src + (size_t)y * (size_t)m->bpl, (size_t)m->width);
	for (y = 0; y < m->height / 2; y++)
		memcpy(dst_uv + (size_t)y * (size_t)m->hstride, src_uv + (size_t)y * (size_t)m->bpl, (size_t)m->width);
	mpp_buffer_sync_end(m->frame_buf);
	return 0;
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

int skvm_media_next(skvm_media *m, int timeout_ms, int force_idr,
		    const uint8_t **data, size_t *len, int *keyframe)
{
	struct pollfd pfd = { .fd = m->fd, .events = POLLIN };
	struct v4l2_buffer b;
	struct v4l2_plane planes[VIDEO_MAX_PLANES];
	MppFrame frame = NULL;
	MppPacket pkt = NULL;
	size_t used, pos = 0;
	int r, key = 0;

	r = poll(&pfd, 1, timeout_ms);
	if (r == 0)
		return 1;
	if (r < 0) {
		if (errno == EINTR)
			return 1;
		snprintf(m->err, sizeof(m->err), "poll: %s", strerror(errno));
		return -1;
	}

	memset(&b, 0, sizeof(b));
	memset(planes, 0, sizeof(planes));
	b.type = m->type;
	b.memory = V4L2_MEMORY_MMAP;
	if (m->mplane) {
		b.m.planes = planes;
		b.length = 1;
	}
	if (xioctl(m->fd, VIDIOC_DQBUF, &b) < 0) {
		if (errno == EAGAIN)
			return 1;
		snprintf(m->err, sizeof(m->err), "DQBUF: %s", strerror(errno));
		return -1;
	}
	if (b.index >= (unsigned int)m->nbuf) {
		snprintf(m->err, sizeof(m->err), "DQBUF: bad index %u", b.index);
		return -1;
	}
	used = m->mplane ? planes[0].bytesused : b.bytesused;
	r = (b.flags & V4L2_BUF_FLAG_ERROR) ? -1 : copy_frame(m, m->map[b.index], used);
	if (xioctl(m->fd, VIDIOC_QBUF, &b) < 0) {
		snprintf(m->err, sizeof(m->err), "QBUF: %s", strerror(errno));
		return -1;
	}
	if (r)
		return 1; /* corrupt/short frame: skip it */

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
	mpp_frame_set_buffer(frame, m->frame_buf);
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

	*data = m->out;
	*len = pos;
	*keyframe = key;
	return 0;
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
	if (m->fd >= 0)
		close(m->fd);
	if (m->ctx) {
		m->mpi->reset(m->ctx);
		mpp_destroy(m->ctx);
	}
	if (m->cfg)
		mpp_enc_cfg_deinit(m->cfg);
	if (m->frame_buf)
		mpp_buffer_put(m->frame_buf);
	if (m->grp)
		mpp_buffer_group_put(m->grp);
	free(m->out);
	free(m);
}
