// SPDX-License-Identifier: GPL-2.0-only

//go:build !arm64

/*
 * GL-RMQ1: capture (V4L2, packed YUYV) + the chip's H.264 encoder, which is
 * a V4L2 mem2mem device. Captured buffers are handed to the encoder as
 * dma-bufs, so no frame is copied.
 */
#include "media.h"

#include <errno.h>
#include <fcntl.h>
#include <glob.h>
#include <poll.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>

#include <linux/videodev2.h>

#define NBUF 4            /* captured frames in flight */
#define ENCODER "ax630c-venc"
#define ENCODE_MS 2500    /* the driver gives up on a frame after 2 s */

struct skvm_media {
	int cap, enc;             /* capture and encoder devices */
	int width, height;
	int nbuf;
	int dmabuf[NBUF];         /* captured frames */
	size_t frame_size;
	uint8_t *out;             /* the encoder's one output buffer */
	size_t out_len;
	int cap_on, enc_on;
	int out_queued;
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

/* The encoder's device node, found by the driver's name for it. */
static int encoder_node(char *node, size_t n)
{
	glob_t g;
	size_t i;
	int found = -1;

	if (glob("/sys/class/video4linux/video*/name", 0, NULL, &g))
		return -1;
	for (i = 0; i < g.gl_pathc && found < 0; i++) {
		char name[64] = "", num[16] = "";
		FILE *f = fopen(g.gl_pathv[i], "re");

		if (!f)
			continue;
		if (fgets(name, sizeof(name), f) && !strncmp(name, ENCODER "\n", sizeof(ENCODER)) &&
		    sscanf(g.gl_pathv[i], "/sys/class/video4linux/video%15[0-9]/name", num) == 1) {
			snprintf(node, n, "/dev/video%s", num);
			found = 0;
		}
		fclose(f);
	}
	globfree(&g);
	return found;
}

static int capture_open(skvm_media *m, const char *dev, char *eb, int el)
{
	struct v4l2_format f = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE };
	struct v4l2_requestbuffers rb = { .count = NBUF, .type = V4L2_BUF_TYPE_VIDEO_CAPTURE,
					  .memory = V4L2_MEMORY_MMAP };
	enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	int i;

	m->cap = open(dev, O_RDWR | O_NONBLOCK | O_CLOEXEC);
	if (m->cap < 0) {
		set_err(eb, el, "open %s: %s", dev, strerror(errno));
		return -1;
	}
	f.fmt.pix.width = (unsigned int)m->width;
	f.fmt.pix.height = (unsigned int)m->height;
	f.fmt.pix.pixelformat = V4L2_PIX_FMT_YUYV;
	f.fmt.pix.field = V4L2_FIELD_NONE;
	if (xioctl(m->cap, VIDIOC_S_FMT, &f) < 0) {
		set_err(eb, el, "capture format: %s", strerror(errno));
		return -1;
	}
	/* The encoder reads lines without padding. */
	if (f.fmt.pix.width != (unsigned int)m->width || f.fmt.pix.height != (unsigned int)m->height ||
	    f.fmt.pix.pixelformat != V4L2_PIX_FMT_YUYV || f.fmt.pix.bytesperline != (unsigned int)m->width * 2) {
		set_err(eb, el, "capture gives %ux%u, line %u, for %dx%d", f.fmt.pix.width, f.fmt.pix.height,
			f.fmt.pix.bytesperline, m->width, m->height);
		return -1;
	}
	if (xioctl(m->cap, VIDIOC_REQBUFS, &rb) < 0 || rb.count < 2) {
		set_err(eb, el, "capture buffers: %s", strerror(errno));
		return -1;
	}
	m->nbuf = rb.count > NBUF ? NBUF : (int)rb.count;
	for (i = 0; i < m->nbuf; i++) {
		struct v4l2_exportbuffer ex = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE, .index = (unsigned int)i,
						.flags = O_CLOEXEC | O_RDWR };
		struct v4l2_buffer b = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE, .memory = V4L2_MEMORY_MMAP,
					 .index = (unsigned int)i };

		if (xioctl(m->cap, VIDIOC_EXPBUF, &ex) < 0) {
			set_err(eb, el, "capture buffer export: %s", strerror(errno));
			return -1;
		}
		m->dmabuf[i] = ex.fd;
		if (xioctl(m->cap, VIDIOC_QBUF, &b) < 0) {
			set_err(eb, el, "capture queue: %s", strerror(errno));
			return -1;
		}
	}
	if (xioctl(m->cap, VIDIOC_STREAMON, &type) < 0) {
		set_err(eb, el, "capture start: %s", strerror(errno));
		return -1;
	}
	m->cap_on = 1;
	return 0;
}

static int set_ctrl(int fd, unsigned int id, int value)
{
	struct v4l2_ext_control c = { .id = id, .value = value };
	struct v4l2_ext_controls cs = { .which = V4L2_CTRL_WHICH_CUR_VAL, .count = 1, .controls = &c };

	return xioctl(fd, VIDIOC_S_EXT_CTRLS, &cs);
}

/* Give the output buffer back to the encoder. */
static int queue_out(skvm_media *m)
{
	struct v4l2_plane p = { .length = (unsigned int)m->out_len };
	struct v4l2_buffer b = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE, .memory = V4L2_MEMORY_MMAP,
				 .index = 0, .length = 1, .m.planes = &p };

	if (m->out_queued)
		return 0;
	if (xioctl(m->enc, VIDIOC_QBUF, &b) < 0)
		return -1;
	m->out_queued = 1;
	return 0;
}

static int encoder_open(skvm_media *m, int fps, int bps, char *eb, int el)
{
	const struct { unsigned int id; int value; } ctrls[] = {
		{ V4L2_CID_MPEG_VIDEO_BITRATE, bps },
		/* Keyframes come on request (new viewer, lost packets). */
		{ V4L2_CID_MPEG_VIDEO_GOP_SIZE, fps * 60 > 65535 ? 65535 : fps * 60 },
		{ V4L2_CID_MPEG_VIDEO_H264_PROFILE, V4L2_MPEG_VIDEO_H264_PROFILE_MAIN },
	};
	struct v4l2_format f = { .type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE };
	struct v4l2_streamparm sp = { .type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE };
	struct v4l2_requestbuffers rb = { .count = NBUF, .type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE,
					  .memory = V4L2_MEMORY_DMABUF };
	struct v4l2_plane p = { 0 };
	struct v4l2_buffer b = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE, .memory = V4L2_MEMORY_MMAP,
				 .index = 0, .length = 1, .m.planes = &p };
	enum v4l2_buf_type type;
	char node[32];
	void *map;
	size_t i;

	if (encoder_node(node, sizeof(node))) {
		set_err(eb, el, "no video encoder");
		return -1;
	}
	m->enc = open(node, O_RDWR | O_NONBLOCK | O_CLOEXEC);
	if (m->enc < 0) {
		set_err(eb, el, "open %s: %s", node, strerror(errno));
		return -1;
	}
	f.fmt.pix_mp.width = (unsigned int)m->width;
	f.fmt.pix_mp.height = (unsigned int)m->height;
	f.fmt.pix_mp.pixelformat = V4L2_PIX_FMT_YUYV;
	f.fmt.pix_mp.field = V4L2_FIELD_NONE;
	f.fmt.pix_mp.num_planes = 1;
	if (xioctl(m->enc, VIDIOC_S_FMT, &f) < 0) {
		set_err(eb, el, "encoder input format: %s", strerror(errno));
		return -1;
	}
	m->frame_size = (size_t)m->width * (size_t)m->height * 2;
	if (f.fmt.pix_mp.width != (unsigned int)m->width || f.fmt.pix_mp.height != (unsigned int)m->height ||
	    f.fmt.pix_mp.plane_fmt[0].sizeimage != m->frame_size) {
		set_err(eb, el, "the encoder doesn't take %dx%d", m->width, m->height);
		return -1;
	}
	memset(&f, 0, sizeof(f));
	f.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
	f.fmt.pix_mp.pixelformat = V4L2_PIX_FMT_H264;
	f.fmt.pix_mp.num_planes = 1;
	if (xioctl(m->enc, VIDIOC_S_FMT, &f) < 0 || f.fmt.pix_mp.pixelformat != V4L2_PIX_FMT_H264) {
		set_err(eb, el, "encoder output format: %s", strerror(errno));
		return -1;
	}
	sp.parm.output.timeperframe.numerator = 1;
	sp.parm.output.timeperframe.denominator = (unsigned int)fps;
	if (xioctl(m->enc, VIDIOC_S_PARM, &sp) < 0) {
		set_err(eb, el, "encoder frame rate: %s", strerror(errno));
		return -1;
	}
	for (i = 0; i < sizeof(ctrls) / sizeof(ctrls[0]); i++)
		if (set_ctrl(m->enc, ctrls[i].id, ctrls[i].value) < 0) {
			set_err(eb, el, "encoder setting %#x=%d: %s", ctrls[i].id, ctrls[i].value, strerror(errno));
			return -1;
		}
	if (xioctl(m->enc, VIDIOC_REQBUFS, &rb) < 0 || rb.count < (unsigned int)m->nbuf) {
		set_err(eb, el, "encoder input buffers: %s", strerror(errno));
		return -1;
	}
	memset(&rb, 0, sizeof(rb));
	rb.count = 1;
	rb.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
	rb.memory = V4L2_MEMORY_MMAP;
	if (xioctl(m->enc, VIDIOC_REQBUFS, &rb) < 0 || rb.count < 1 || xioctl(m->enc, VIDIOC_QUERYBUF, &b) < 0) {
		set_err(eb, el, "encoder output buffer: %s", strerror(errno));
		return -1;
	}
	map = mmap(NULL, p.length, PROT_READ, MAP_SHARED, m->enc, p.m.mem_offset);
	if (map == MAP_FAILED) {
		set_err(eb, el, "encoder output map: %s", strerror(errno));
		return -1;
	}
	m->out = map;
	m->out_len = p.length;
	type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE;
	if (xioctl(m->enc, VIDIOC_STREAMON, &type) == 0) {
		type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
		if (xioctl(m->enc, VIDIOC_STREAMON, &type) == 0) {
			m->enc_on = 1;
			return 0;
		}
	}
	set_err(eb, el, "encoder start: %s", strerror(errno));
	return -1;
}

static skvm_media *media_new(int width, int height)
{
	skvm_media *m = calloc(1, sizeof(*m));
	int i;

	if (!m)
		return NULL;
	m->cap = m->enc = -1;
	for (i = 0; i < NBUF; i++)
		m->dmabuf[i] = -1;
	m->width = width;
	m->height = height;
	return m;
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
	m = media_new(width, height);
	if (!m) {
		set_err(errbuf, errlen, "out of memory");
		return NULL;
	}
	if (capture_open(m, dev, errbuf, errlen) || encoder_open(m, fps, bitrate_bps, errbuf, errlen)) {
		skvm_media_close(m);
		return NULL;
	}
	return m;
}

/* Encodes frame i into the output buffer. Returns its length, 0 when the
 * encoder dropped the frame, or -1. */
static long encode(skvm_media *m, int i, int force_idr, int *keyframe)
{
	struct v4l2_plane p = { .bytesused = (unsigned int)m->frame_size, .length = (unsigned int)m->frame_size,
				.m.fd = m->dmabuf[i] };
	struct v4l2_buffer b = { .type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE, .memory = V4L2_MEMORY_DMABUF,
				 .index = (unsigned int)i, .length = 1, .m.planes = &p };
	struct pollfd pfd = { .fd = m->enc, .events = POLLIN };
	long len;
	int r;

	if (queue_out(m)) {
		set_err(m->err, sizeof(m->err), "encoder output queue: %s", strerror(errno));
		return -1;
	}
	if (force_idr && set_ctrl(m->enc, V4L2_CID_MPEG_VIDEO_FORCE_KEY_FRAME, 1) < 0) {
		set_err(m->err, sizeof(m->err), "keyframe request: %s", strerror(errno));
		return -1;
	}
	if (xioctl(m->enc, VIDIOC_QBUF, &b) < 0) {
		set_err(m->err, sizeof(m->err), "encoder input queue: %s", strerror(errno));
		return -1;
	}
	do {
		r = poll(&pfd, 1, ENCODE_MS);
	} while (r < 0 && errno == EINTR);
	if (r <= 0) {
		set_err(m->err, sizeof(m->err), "the encoder doesn't answer");
		return -1;
	}
	memset(&p, 0, sizeof(p));
	memset(&b, 0, sizeof(b));
	b.type = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE;
	b.memory = V4L2_MEMORY_MMAP;
	b.length = 1;
	b.m.planes = &p;
	if (xioctl(m->enc, VIDIOC_DQBUF, &b) < 0) {
		set_err(m->err, sizeof(m->err), "encoder output: %s", strerror(errno));
		return -1;
	}
	m->out_queued = 0;
	len = (b.flags & V4L2_BUF_FLAG_ERROR) || p.bytesused > m->out_len ? 0 : (long)p.bytesused;
	*keyframe = b.flags & V4L2_BUF_FLAG_KEYFRAME ? 1 : 0;

	memset(&p, 0, sizeof(p));
	memset(&b, 0, sizeof(b));
	b.type = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE;
	b.memory = V4L2_MEMORY_DMABUF;
	b.length = 1;
	b.m.planes = &p;
	if (xioctl(m->enc, VIDIOC_DQBUF, &b) < 0) {
		set_err(m->err, sizeof(m->err), "encoder input: %s", strerror(errno));
		return -1;
	}
	return len;
}

int skvm_media_next(skvm_media *m, int timeout_ms, int force_idr,
		    const uint8_t **data, size_t *len, int *keyframe)
{
	struct pollfd pfd = { .fd = m->cap, .events = POLLIN };
	struct v4l2_buffer b = { .type = V4L2_BUF_TYPE_VIDEO_CAPTURE, .memory = V4L2_MEMORY_MMAP };
	long n = 0;
	int r;

	r = poll(&pfd, 1, timeout_ms);
	if (r == 0 || (r < 0 && errno == EINTR))
		return 1;
	if (r < 0) {
		set_err(m->err, sizeof(m->err), "poll: %s", strerror(errno));
		return -1;
	}
	if (xioctl(m->cap, VIDIOC_DQBUF, &b) < 0) {
		if (errno == EAGAIN)
			return 1;
		set_err(m->err, sizeof(m->err), "DQBUF: %s", strerror(errno));
		return -1;
	}
	if (b.index >= (unsigned int)m->nbuf) {
		set_err(m->err, sizeof(m->err), "DQBUF: bad index %u", b.index);
		return -1;
	}
	if (!(b.flags & V4L2_BUF_FLAG_ERROR) && b.bytesused >= m->frame_size)
		n = encode(m, (int)b.index, force_idr, keyframe);
	if (n < 0)
		return -1;
	r = (int)b.index;
	memset(&b, 0, sizeof(b));
	b.type = V4L2_BUF_TYPE_VIDEO_CAPTURE;
	b.memory = V4L2_MEMORY_MMAP;
	b.index = (unsigned int)r;
	if (xioctl(m->cap, VIDIOC_QBUF, &b) < 0) {
		set_err(m->err, sizeof(m->err), "QBUF: %s", strerror(errno));
		return -1;
	}
	if (n == 0)
		return 1; /* damaged or dropped frame: skip it */
	*data = m->out;
	*len = (size_t)n;
	return 0;
}

/* Captured frames always go to the encoder as dma-bufs. */
int skvm_media_direct(skvm_media *m)
{
	(void)m;
	return 1;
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
	/* Closing the encoder first ends its use of the captured frames. */
	if (m->out)
		munmap(m->out, m->out_len);
	if (m->enc >= 0)
		close(m->enc);
	if (m->cap_on) {
		enum v4l2_buf_type type = V4L2_BUF_TYPE_VIDEO_CAPTURE;

		xioctl(m->cap, VIDIOC_STREAMOFF, &type);
	}
	for (i = 0; i < NBUF; i++)
		if (m->dmabuf[i] >= 0)
			close(m->dmabuf[i]);
	if (m->cap >= 0)
		close(m->cap);
	free(m);
}
