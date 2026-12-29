// SPDX-License-Identifier: GPL-2.0-only
/* Reading the input mode from the video bridge (V4L2 subdev), on every board. */
#include "media.h"

#include <errno.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>

#include <linux/v4l2-subdev.h>
#include <linux/videodev2.h>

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
