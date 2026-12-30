// SPDX-License-Identifier: GPL-2.0-only
/*
 * GScoolink GSV1127x to MIPI CSI-2 receiver (GL.iNet GL-RMQ1: DisplayPort
 * from the computer's USB-C port)
 *
 * Written for SecureKVM: the RM4PE's driver (kernel/drivers/media/i2c) for
 * mainline Linux and without the Rockchip parts. The GSV1127x runs its own firmware: it locks to the
 * input by itself and reports the input timings in a small register
 * window, so this driver only powers the chip up, reads that window, turns
 * the CSI-2 output on and off and tells the capture side about changes.
 * It never writes the chip's firmware.
 *
 * Registers are addressed with two bytes; every register this driver uses
 * is in page 0xff:
 *
 *   0xff14/15  active width (big endian)    0xff30/31  horizontal front porch
 *   0xff16/17  active height                0xff32/33  horizontal sync
 *   0xff18     frame rate (Hz)              0xff34/35  horizontal back porch
 *   0xff3c/3d  chip ID, 0x6127              0xff36/37  vertical front porch
 *   0xff3e/3f  firmware version             0xff38/39  vertical sync
 *   0xff69     CSI-2 output: 0x00 on,       0xff3a/3b  vertical back porch
 *              0x20 off                     0xff73     bit 0: input locked (HDMI)
 *   0xff10     bit 0: input locked (DisplayPort); 0xff13: its pixel clock in MHz
 *   0xff6a     bit 0: CSI-2 output running
 *
 * No interrupt line is known, so the input is polled once a second.
 *
 * EDID: the chip keeps the EDID it presents to the computer in RAM (lost at
 * power-off), loaded through a mailbox, the same way as GL's
 * gsv1127x_upgrade -e:
 *
 *   0xff19     command/status: 0x90 + n loads 64-byte block n (0-3) from
 *              0xff40-0xff7f, then reads back 2 when done; 0x98 applies,
 *              then 0x01 and 0x00 finish. Applying makes the computer read
 *              the new EDID (the chip pulses hot-plug itself).
 *              Nothing else may use the chip meanwhile, see edid_write().
 *
 * sysfs, root only: "edid" takes a 256-byte EDID (base block and one
 * extension) and loads it.
 */

#include <linux/delay.h>
#include <linux/gpio/consumer.h>
#include <linux/i2c.h>
#include <linux/mod_devicetable.h>
#include <linux/module.h>
#include <linux/of_graph.h>
#include <linux/v4l2-dv-timings.h>
#include <linux/videodev2.h>
#include <linux/workqueue.h>
#include <media/v4l2-ctrls.h>
#include <media/v4l2-device.h>
#include <media/v4l2-dv-timings.h>
#include <media/v4l2-event.h>
#include <media/v4l2-fwnode.h>

#define GSV1127X_NAME		"GSV1127X"
#define GSV1127X_CHIP_ID	0x6127

#define REG_PAGE		0xff
#define REG_WIDTH		0x14
#define REG_HEIGHT		0x16
#define REG_FPS			0x18
#define REG_HFP			0x30
#define REG_HSYNC		0x32
#define REG_HBP			0x34
#define REG_VFP			0x36
#define REG_VSYNC		0x38
#define REG_VBP			0x3a
#define REG_CHIP_ID		0x3c
#define REG_FW_VERSION		0x3e
#define REG_EDID_CMD		0x19
#define  EDID_CMD_LOAD		0x90	/* + block 0-3 */
#define  EDID_CMD_APPLY		0x98
#define  EDID_DONE		0x02
#define REG_EDID_DATA		0x40
#define EDID_SIZE		256
#define EDID_BLOCK		64
#define REG_STREAM		0x69
#define  STREAM_ON		0x00
#define  STREAM_OFF		0x20
#define REG_OUTPUT		0x6a
#define  OUTPUT_RUNNING		BIT(0)
#define REG_STATUS		0x73	/* HDMI input (GL-RM4PE) */
#define REG_STATUS_DP		0x10	/* DisplayPort input (GL-RMQ1); 0x73 stays 0 */
#define  STATUS_LOCKED		BIT(0)

#define LINK_FREQ		600000000
#define PIXEL_RATE		600000000
#define POLL_MS			1000

static const s64 link_freq_menu[] = { LINK_FREQ };

static const struct v4l2_dv_timings_cap gsv1127x_timings_cap = {
	.type = V4L2_DV_BT_656_1120,
	V4L2_INIT_BT_TIMINGS(64, 4096, 64, 2160, 0, 600000000,
			     V4L2_DV_BT_STD_CEA861 | V4L2_DV_BT_STD_DMT |
			     V4L2_DV_BT_STD_GTF | V4L2_DV_BT_STD_CVT,
			     V4L2_DV_BT_CAP_PROGRESSIVE |
			     V4L2_DV_BT_CAP_REDUCED_BLANKING |
			     V4L2_DV_BT_CAP_CUSTOM)
};

struct gsv1127x {
	struct v4l2_subdev sd;
	struct media_pad pad;
	struct v4l2_ctrl_handler hdl;
	struct i2c_client *client;
	struct v4l2_mbus_config_mipi_csi2 bus;
	struct gpio_desc *reset_gpio;
	struct gpio_desc *pwdn_gpio;
	struct gpio_desc *pwdnn_gpio;
	struct delayed_work poll;
	struct mutex lock;		/* timings, locked, streaming */
	struct mutex edid_lock;		/* one EDID load at a time */
	struct v4l2_dv_timings timings;	/* last valid input timings */
	unsigned int fps;
	bool locked;			/* input present and timings valid */
	bool streaming;
	u8 status_reg;
	bool parked;		/* set up by the chip, then switched off by us */
};

static inline struct gsv1127x *to_gsv(struct v4l2_subdev *sd)
{
	return container_of(sd, struct gsv1127x, sd);
}

static int gsv_read(struct gsv1127x *gsv, u8 reg, u8 *val, int n)
{
	u8 addr[2] = { REG_PAGE, reg };
	struct i2c_msg msgs[2] = {
		{ .addr = gsv->client->addr, .len = 2, .buf = addr },
		{ .addr = gsv->client->addr, .flags = I2C_M_RD, .len = n, .buf = val },
	};
	int ret = i2c_transfer(gsv->client->adapter, msgs, 2);

	if (ret != 2) {
		dev_err_ratelimited(&gsv->client->dev, "read 0x%02x%02x failed (%d)\n",
				    REG_PAGE, reg, ret);
		return ret < 0 ? ret : -EIO;
	}
	return 0;
}

static int gsv_read16(struct gsv1127x *gsv, u8 reg, u32 *val)
{
	u8 b[2];
	int ret = gsv_read(gsv, reg, b, 2);

	if (!ret)
		*val = b[0] << 8 | b[1];
	return ret;
}

static int gsv_write(struct gsv1127x *gsv, u8 reg, u8 val)
{
	u8 buf[3] = { REG_PAGE, reg, val };
	struct i2c_msg msg = { .addr = gsv->client->addr, .len = 3, .buf = buf };
	int ret = i2c_transfer(gsv->client->adapter, &msg, 1);

	if (ret != 1) {
		dev_err_ratelimited(&gsv->client->dev, "write 0x%02x%02x failed (%d)\n",
				    REG_PAGE, reg, ret);
		return ret < 0 ? ret : -EIO;
	}
	return 0;
}

static int gsv_write_block(struct gsv1127x *gsv, u8 reg, const u8 *val, int n)
{
	u8 buf[2 + EDID_BLOCK] = { REG_PAGE, reg };
	struct i2c_msg msg = { .addr = gsv->client->addr, .len = 2 + n, .buf = buf };
	int ret;

	if (n > EDID_BLOCK)
		return -EINVAL;
	memcpy(buf + 2, val, n);
	ret = i2c_transfer(gsv->client->adapter, &msg, 1);
	return ret == 1 ? 0 : ret < 0 ? ret : -EIO;
}

/* Sends a mailbox command and waits until the chip has carried it out. */
static int gsv_edid_cmd(struct gsv1127x *gsv, u8 cmd)
{
	int n, ret;
	u8 st;

	ret = gsv_write(gsv, REG_EDID_CMD, cmd);
	for (n = 0; !ret; n++) {
		ret = gsv_read(gsv, REG_EDID_CMD, &st, 1);
		if (ret || st == EDID_DONE)
			break;
		if (n >= 2000)	/* about two seconds */
			return -ETIMEDOUT;
		usleep_range(500, 1000);
	}
	return ret;
}

/*
 * Loads a 256-byte EDID into the chip's RAM (see the top of the file). The
 * first command turns the status registers into the mailbox. It must be over
 * before the first block is written: until then the chip still copies the old
 * contents, and the computer gets a mixture. (GL's tool doesn't wait.)
 */
static int gsv_load_edid(struct gsv1127x *gsv, const u8 *edid)
{
	int i, ret;

	ret = gsv_edid_cmd(gsv, EDID_CMD_LOAD);
	if (ret == -ETIMEDOUT)	/* only a delay here: there is no block yet */
		ret = 0;
	for (i = 0; !ret && i < EDID_SIZE / EDID_BLOCK; i++) {
		ret = gsv_write_block(gsv, REG_EDID_DATA, edid + i * EDID_BLOCK, EDID_BLOCK);
		if (!ret)
			ret = gsv_edid_cmd(gsv, EDID_CMD_LOAD + i);
	}
	if (!ret) {
		ret = gsv_write(gsv, REG_EDID_CMD, EDID_CMD_APPLY);
		usleep_range(10000, 11000);
	}
	/* Leave the mailbox idle even after an error. */
	gsv_write(gsv, REG_EDID_CMD, 0x01);
	usleep_range(10000, 11000);
	gsv_write(gsv, REG_EDID_CMD, 0x00);
	if (ret)
		dev_err(&gsv->client->dev, "EDID load failed (%d)\n", ret);
	return ret;
}

static void gsv_output(struct gsv1127x *gsv, bool on)
{
	gsv_write(gsv, REG_STREAM, on ? STREAM_ON : STREAM_OFF);
}

/* Waits until the output has really started or stopped. */
static bool gsv_output_wait(struct gsv1127x *gsv, bool on)
{
	u8 st;
	int n;

	for (n = 0; n < 100; n++) {
		if (gsv_read(gsv, REG_OUTPUT, &st, 1))
			return false;
		if (!!(st & OUTPUT_RUNNING) == on)
			return true;
		usleep_range(5000, 6000);
	}
	return false;
}

/*
 * The chip sets its output up by itself when it locks to the input, and only
 * if the output is not switched off then: otherwise the next start sends
 * garbage. So it stays on without an input, and is switched off here once it
 * has run, because the receiver must start before the output does.
 */
static void gsv_park(struct gsv1127x *gsv)
{
	if (gsv->parked)
		return;
	if (!gsv_output_wait(gsv, true))
		dev_warn(&gsv->client->dev, "the output did not start by itself\n");
	gsv_output(gsv, false);
	gsv_output_wait(gsv, false);
	gsv->parked = true;
}

/* Reads the input timings; -ENOLINK without a usable input. */
static int gsv_read_timings(struct gsv1127x *gsv, struct v4l2_dv_timings *t,
			    unsigned int *fps)
{
	struct v4l2_bt_timings *bt = &t->bt;
	u32 w, h, hfp, hs, hbp, vfp, vs, vbp;
	u64 htotal, vtotal;
	u8 status, rate;
	int ret;

	ret = gsv_read(gsv, gsv->status_reg, &status, 1);
	if (ret)
		return ret;
	if (!(status & STATUS_LOCKED))
		return -ENOLINK;

	ret = gsv_read16(gsv, REG_WIDTH, &w) ?: gsv_read16(gsv, REG_HEIGHT, &h) ?:
	      gsv_read(gsv, REG_FPS, &rate, 1) ?:
	      gsv_read16(gsv, REG_HFP, &hfp) ?: gsv_read16(gsv, REG_HSYNC, &hs) ?:
	      gsv_read16(gsv, REG_HBP, &hbp) ?: gsv_read16(gsv, REG_VFP, &vfp) ?:
	      gsv_read16(gsv, REG_VSYNC, &vs) ?: gsv_read16(gsv, REG_VBP, &vbp);
	if (ret)
		return ret;

	/* The window is updated while the chip locks: refuse a half-read one. */
	if (w < 64 || h < 64 || w > 4096 || h > 2160 || (w & 1) || (h & 1) ||
	    rate < 1 || rate > 240 || !hs || !vs)
		return -ENOLINK;

	htotal = w + hfp + hs + hbp;
	vtotal = h + vfp + vs + vbp;
	memset(t, 0, sizeof(*t));
	t->type = V4L2_DV_BT_656_1120;
	bt->width = w;
	bt->height = h;
	bt->hfrontporch = hfp;
	bt->hsync = hs;
	bt->hbackporch = hbp;
	bt->vfrontporch = vfp;
	bt->vsync = vs;
	bt->vbackporch = vbp;
	/* The chip reports the frame rate, not the pixel clock. */
	bt->pixelclock = htotal * vtotal * rate;
	*fps = rate;

	if (!v4l2_valid_dv_timings(t, &gsv1127x_timings_cap, NULL, NULL))
		return -ERANGE;
	return 0;
}

/* The chip rounds the frame rate: 60 Hz reads as 60 and 61 in turn. */
static bool gsv_same_input(struct gsv1127x *gsv, const struct v4l2_dv_timings *t,
			   unsigned int fps)
{
	struct v4l2_dv_timings u = *t;

	u.bt.pixelclock = gsv->timings.bt.pixelclock;
	return abs((int)fps - (int)gsv->fps) <= 1 &&
	       v4l2_match_dv_timings(&gsv->timings, &u, 0, false);
}

/* Tells the capture side; it reads the new state with the usual calls. */
static void gsv_input_changed(struct gsv1127x *gsv, bool present)
{
	static const struct v4l2_event ev = {
		.type = V4L2_EVENT_SOURCE_CHANGE,
		.u.src_change.changes = V4L2_EVENT_SRC_CH_RESOLUTION,
	};

	if (!present)
		dev_info(&gsv->client->dev, "no input\n");
	if (gsv->sd.devnode)
		v4l2_subdev_notify_event(&gsv->sd, &ev);
}

/*
 * The mailbox shares its registers with the output switch (0xff69, 0xff6a),
 * which the poll and s_stream use, so both keep off the chip during a load. The
 * output is off half a second before and after, as GL's firmware does it.
 */
static ssize_t edid_write(struct file *f, struct kobject *kobj,
			  const struct bin_attribute *attr, char *buf, loff_t off, size_t count)
{
	struct gsv1127x *gsv = to_gsv(i2c_get_clientdata(to_i2c_client(kobj_to_dev(kobj))));
	bool was_locked;
	int ret;

	/* The whole EDID in one write. */
	if (off != 0 || count != EDID_SIZE)
		return -EINVAL;

	mutex_lock(&gsv->edid_lock);
	cancel_delayed_work_sync(&gsv->poll);
	/* The computer lets go of the input anyway; unlocked, s_stream does nothing. */
	mutex_lock(&gsv->lock);
	was_locked = gsv->locked;
	gsv->locked = false;
	mutex_unlock(&gsv->lock);
	if (was_locked)
		gsv_input_changed(gsv, false);

	gsv_output(gsv, false);
	msleep(500);
	ret = gsv_load_edid(gsv, buf);
	msleep(500);
	gsv_output(gsv, true);	/* on without an input, see gsv_park() */
	gsv->parked = false;

	schedule_delayed_work(&gsv->poll, 0);
	mutex_unlock(&gsv->edid_lock);
	return ret ? ret : count;
}
static BIN_ATTR_WO(edid, EDID_SIZE);

static void gsv_poll(struct work_struct *work)
{
	struct gsv1127x *gsv = container_of(to_delayed_work(work), struct gsv1127x, poll);
	struct v4l2_dv_timings t;
	unsigned int fps = 0;
	bool changed = false;
	int ret;

	ret = gsv_read_timings(gsv, &t, &fps);

	mutex_lock(&gsv->lock);
	if (ret) {
		changed = gsv->locked;
		gsv->locked = false;
		if (changed) {
			gsv_output(gsv, true);
			gsv->parked = false;
		}
	} else if (!gsv->locked || !gsv_same_input(gsv, &t, fps)) {
		changed = true;
		gsv->timings = t;
		gsv->fps = fps;
		gsv->locked = true;
		/* The capture side restarts at the new size and turns it on again. */
		if (gsv->parked)
			gsv_output(gsv, false);
		else
			gsv_park(gsv);
		v4l2_print_dv_timings(gsv->sd.name, "input: ", &t, false);
	}
	mutex_unlock(&gsv->lock);

	if (changed)
		gsv_input_changed(gsv, !ret);
	schedule_delayed_work(&gsv->poll, msecs_to_jiffies(POLL_MS));
}

static int gsv_subscribe_event(struct v4l2_subdev *sd, struct v4l2_fh *fh,
			       struct v4l2_event_subscription *sub)
{
	switch (sub->type) {
	case V4L2_EVENT_SOURCE_CHANGE:
		return v4l2_src_change_event_subdev_subscribe(sd, fh, sub);
	case V4L2_EVENT_CTRL:
		return v4l2_ctrl_subdev_subscribe_event(sd, fh, sub);
	default:
		return -EINVAL;
	}
}

static int gsv_g_input_status(struct v4l2_subdev *sd, u32 *status)
{
	struct gsv1127x *gsv = to_gsv(sd);

	mutex_lock(&gsv->lock);
	*status = gsv->locked ? 0 : V4L2_IN_ST_NO_SIGNAL;
	mutex_unlock(&gsv->lock);
	return 0;
}

static int gsv_query_dv_timings(struct v4l2_subdev *sd, unsigned int pad,
				struct v4l2_dv_timings *t)
{
	struct gsv1127x *gsv = to_gsv(sd);
	int ret = 0;

	mutex_lock(&gsv->lock);
	if (gsv->locked)
		*t = gsv->timings;
	else
		ret = -ENOLINK;
	mutex_unlock(&gsv->lock);
	return ret;
}

static int gsv_g_dv_timings(struct v4l2_subdev *sd, unsigned int pad,
				struct v4l2_dv_timings *t)
{
	struct gsv1127x *gsv = to_gsv(sd);

	mutex_lock(&gsv->lock);
	*t = gsv->timings;
	mutex_unlock(&gsv->lock);
	return 0;
}

/* The receiver follows its input; the timings can't be set. */
static int gsv_s_dv_timings(struct v4l2_subdev *sd, unsigned int pad,
				struct v4l2_dv_timings *t)
{
	struct gsv1127x *gsv = to_gsv(sd);
	int ret = 0;

	mutex_lock(&gsv->lock);
	if (!v4l2_match_dv_timings(&gsv->timings, t, 0, false))
		ret = -EINVAL;
	mutex_unlock(&gsv->lock);
	return ret;
}

static int gsv_enum_dv_timings(struct v4l2_subdev *sd, struct v4l2_enum_dv_timings *t)
{
	if (t->pad)
		return -EINVAL;
	return v4l2_enum_dv_timings_cap(t, &gsv1127x_timings_cap, NULL, NULL);
}

static int gsv_dv_timings_cap(struct v4l2_subdev *sd, struct v4l2_dv_timings_cap *cap)
{
	if (cap->pad)
		return -EINVAL;
	*cap = gsv1127x_timings_cap;
	return 0;
}

static int gsv_s_stream(struct v4l2_subdev *sd, int enable)
{
	struct gsv1127x *gsv = to_gsv(sd);
	bool ok = true;

	mutex_lock(&gsv->lock);
	gsv->streaming = enable;
	/* Without an input the output stays on, see gsv_park(). */
	if (gsv->locked) {
		if (enable)
			gsv_park(gsv);
		gsv_output(gsv, enable);
		ok = gsv_output_wait(gsv, enable);
	}
	mutex_unlock(&gsv->lock);
	if (!ok)
		dev_warn(&gsv->client->dev, "the output did not %s\n",
			 enable ? "start" : "stop");
	return 0;
}

static int gsv_get_frame_interval(struct v4l2_subdev *sd, struct v4l2_subdev_state *state,
				struct v4l2_subdev_frame_interval *fi)
{
	struct gsv1127x *gsv = to_gsv(sd);

	mutex_lock(&gsv->lock);
	fi->interval.numerator = 1;
	fi->interval.denominator = gsv->fps ?: 60;
	mutex_unlock(&gsv->lock);
	return 0;
}

static int gsv_get_mbus_config(struct v4l2_subdev *sd, unsigned int pad,
			       struct v4l2_mbus_config *cfg)
{
	cfg->type = V4L2_MBUS_CSI2_DPHY;
	cfg->bus.mipi_csi2 = to_gsv(sd)->bus;
	return 0;
}

static int gsv_enum_mbus_code(struct v4l2_subdev *sd, struct v4l2_subdev_state *state,
			      struct v4l2_subdev_mbus_code_enum *code)
{
	if (code->index)
		return -EINVAL;
	code->code = MEDIA_BUS_FMT_UYVY8_1X16;
	return 0;
}

/* Current size of the input (1920x1080 before the first lock). */
static void gsv_cur_size(struct gsv1127x *gsv, u32 *w, u32 *h, u32 *fps)
{
	mutex_lock(&gsv->lock);
	*w = gsv->timings.bt.width ?: 1920;
	*h = gsv->timings.bt.height ?: 1080;
	*fps = gsv->fps ?: 60;
	mutex_unlock(&gsv->lock);
}

static int gsv_enum_frame_size(struct v4l2_subdev *sd, struct v4l2_subdev_state *state,
			       struct v4l2_subdev_frame_size_enum *fse)
{
	u32 w, h, fps;

	if (fse->index || fse->code != MEDIA_BUS_FMT_UYVY8_1X16)
		return -EINVAL;
	gsv_cur_size(to_gsv(sd), &w, &h, &fps);
	fse->min_width = fse->max_width = w;
	fse->min_height = fse->max_height = h;
	return 0;
}

static int gsv_enum_frame_interval(struct v4l2_subdev *sd, struct v4l2_subdev_state *state,
				   struct v4l2_subdev_frame_interval_enum *fie)
{
	u32 w, h, fps;

	if (fie->index || fie->code != MEDIA_BUS_FMT_UYVY8_1X16)
		return -EINVAL;
	gsv_cur_size(to_gsv(sd), &w, &h, &fps);
	fie->width = w;
	fie->height = h;
	fie->interval.numerator = 1;
	fie->interval.denominator = fps;
	return 0;
}

/* get_fmt and set_fmt both report the input's format: it can't be changed. */
static int gsv_get_fmt(struct v4l2_subdev *sd, struct v4l2_subdev_state *state,
		       struct v4l2_subdev_format *fmt)
{
	u32 w, h, fps;

	if (fmt->pad)
		return -EINVAL;
	gsv_cur_size(to_gsv(sd), &w, &h, &fps);
	memset(&fmt->format, 0, sizeof(fmt->format));
	fmt->format.code = MEDIA_BUS_FMT_UYVY8_1X16;
	fmt->format.width = w;
	fmt->format.height = h;
	fmt->format.field = V4L2_FIELD_NONE;
	fmt->format.colorspace = V4L2_COLORSPACE_SRGB;
	return 0;
}

static const struct v4l2_subdev_core_ops gsv_core_ops = {
	.subscribe_event = gsv_subscribe_event,
	.unsubscribe_event = v4l2_event_subdev_unsubscribe,
};

static const struct v4l2_subdev_video_ops gsv_video_ops = {
	.g_input_status = gsv_g_input_status,
	.s_stream = gsv_s_stream,
};

static const struct v4l2_subdev_pad_ops gsv_pad_ops = {
	.enum_mbus_code = gsv_enum_mbus_code,
	.enum_frame_size = gsv_enum_frame_size,
	.enum_frame_interval = gsv_enum_frame_interval,
	.get_fmt = gsv_get_fmt,
	.set_fmt = gsv_get_fmt,
	.get_frame_interval = gsv_get_frame_interval,
	.s_dv_timings = gsv_s_dv_timings,
	.g_dv_timings = gsv_g_dv_timings,
	.query_dv_timings = gsv_query_dv_timings,
	.enum_dv_timings = gsv_enum_dv_timings,
	.dv_timings_cap = gsv_dv_timings_cap,
	.get_mbus_config = gsv_get_mbus_config,
};

static const struct v4l2_subdev_ops gsv_ops = {
	.core = &gsv_core_ops,
	.video = &gsv_video_ops,
	.pad = &gsv_pad_ops,
};

static int gsv_parse_dt(struct gsv1127x *gsv)
{
	struct device *dev = &gsv->client->dev;
	struct v4l2_fwnode_endpoint ep = { .bus_type = V4L2_MBUS_CSI2_DPHY };
	struct device_node *epn;
	int ret;

	epn = of_graph_get_next_endpoint(dev->of_node, NULL);
	if (!epn)
		return dev_err_probe(dev, -EINVAL, "missing endpoint\n");
	ret = v4l2_fwnode_endpoint_parse(of_fwnode_handle(epn), &ep);
	of_node_put(epn);
	if (ret || !ep.bus.mipi_csi2.num_data_lanes)
		return dev_err_probe(dev, ret ?: -EINVAL, "missing CSI-2 endpoint properties\n");
	gsv->bus = ep.bus.mipi_csi2;

	/* Asserted until power-up: reset is active low in the device tree. */
	gsv->reset_gpio = devm_gpiod_get(dev, "reset", GPIOD_OUT_HIGH);
	if (IS_ERR(gsv->reset_gpio))
		return dev_err_probe(dev, PTR_ERR(gsv->reset_gpio), "reset-gpios\n");
	gsv->pwdn_gpio = devm_gpiod_get(dev, "pwdn", GPIOD_OUT_LOW);
	if (IS_ERR(gsv->pwdn_gpio))
		return dev_err_probe(dev, PTR_ERR(gsv->pwdn_gpio), "pwdn-gpios\n");
	gsv->pwdnn_gpio = devm_gpiod_get(dev, "pwdnn", GPIOD_OUT_LOW);
	if (IS_ERR(gsv->pwdnn_gpio))
		return dev_err_probe(dev, PTR_ERR(gsv->pwdnn_gpio), "pwdnn-gpios\n");
	return 0;
}

/* GL's sequence: 1.2 V rail, 3.3 V rail, then release reset and let it boot. */
static void gsv_power_on(struct gsv1127x *gsv)
{
	/*
	 * Off for a while first, as GL's driver does on the GL-RMQ1: over USB-C
	 * the computer may still be sending from before our start, and trains
	 * the link again only when it sees the display go away.
	 */
	msleep(500);
	gpiod_set_value_cansleep(gsv->pwdnn_gpio, 1);
	usleep_range(1000, 2000);
	gpiod_set_value_cansleep(gsv->pwdn_gpio, 1);
	gpiod_set_value_cansleep(gsv->reset_gpio, 0);
	msleep(1200);
}

static int gsv1127x_probe(struct i2c_client *client)
{
	struct device *dev = &client->dev;
	struct gsv1127x *gsv;
	struct v4l2_subdev *sd;
	u32 id;
	u8 ver[2];
	int ret;

	gsv = devm_kzalloc(dev, sizeof(*gsv), GFP_KERNEL);
	if (!gsv)
		return -ENOMEM;
	gsv->client = client;
	gsv->status_reg = (uintptr_t)device_get_match_data(dev) ?: REG_STATUS;
	mutex_init(&gsv->lock);
	mutex_init(&gsv->edid_lock);
	INIT_DELAYED_WORK(&gsv->poll, gsv_poll);

	ret = gsv_parse_dt(gsv);
	if (ret)
		return ret;
	gsv_power_on(gsv);

	ret = gsv_read16(gsv, REG_CHIP_ID, &id);
	if (ret)
		return dev_err_probe(dev, ret, "no reply\n");
	if (id != GSV1127X_CHIP_ID)
		return dev_err_probe(dev, -ENODEV, "chip ID 0x%04x, expected 0x%04x\n",
				     id, GSV1127X_CHIP_ID);
	if (!gsv_read(gsv, REG_FW_VERSION, ver, 2))
		dev_info(dev, "GSV1127x firmware %x.%x\n", ver[0], ver[1]);

	v4l2_ctrl_handler_init(&gsv->hdl, 2);
	v4l2_ctrl_new_int_menu(&gsv->hdl, NULL, V4L2_CID_LINK_FREQ, 0, 0, link_freq_menu);
	v4l2_ctrl_new_std(&gsv->hdl, NULL, V4L2_CID_PIXEL_RATE, 0, PIXEL_RATE, 1, PIXEL_RATE);
	if (gsv->hdl.error) {
		ret = gsv->hdl.error;
		goto err_hdl;
	}

	sd = &gsv->sd;
	v4l2_i2c_subdev_init(sd, client, &gsv_ops);
	sd->ctrl_handler = &gsv->hdl;
	sd->flags |= V4L2_SUBDEV_FL_HAS_DEVNODE | V4L2_SUBDEV_FL_HAS_EVENTS;
	gsv->pad.flags = MEDIA_PAD_FL_SOURCE;
	sd->entity.function = MEDIA_ENT_F_VID_IF_BRIDGE;
	ret = media_entity_pads_init(&sd->entity, 1, &gsv->pad);
	if (ret)
		goto err_hdl;
	/* skvmd finds the bridge by this name. */
	snprintf(sd->name, sizeof(sd->name), "gsv1127x %s", dev_name(dev));

	ret = v4l2_async_register_subdev(sd);
	if (ret)
		goto err_entity;

	ret = device_create_bin_file(dev, &bin_attr_edid);
	if (ret)
		dev_warn(dev, "no edid file (%d)\n", ret);
	schedule_delayed_work(&gsv->poll, 0);
	return 0;

err_entity:
	media_entity_cleanup(&sd->entity);
err_hdl:
	v4l2_ctrl_handler_free(&gsv->hdl);
	return ret;
}

static void gsv1127x_remove(struct i2c_client *client)
{
	struct v4l2_subdev *sd = i2c_get_clientdata(client);
	struct gsv1127x *gsv = to_gsv(sd);

	device_remove_bin_file(&client->dev, &bin_attr_edid);
	cancel_delayed_work_sync(&gsv->poll);
	v4l2_async_unregister_subdev(sd);
	media_entity_cleanup(&sd->entity);
	v4l2_ctrl_handler_free(&gsv->hdl);
	gpiod_set_value_cansleep(gsv->reset_gpio, 1);
}

static const struct of_device_id gsv1127x_of_match[] = {
	{ .compatible = "gscoolink,gsv1127x", .data = (void *)REG_STATUS },
	{ .compatible = "gscoolink,gsv1127x-dp", .data = (void *)REG_STATUS_DP },
	{ }
};
MODULE_DEVICE_TABLE(of, gsv1127x_of_match);

static struct i2c_driver gsv1127x_driver = {
	.driver = {
		.name = "gsv1127x",
		.of_match_table = gsv1127x_of_match,
		/* Power-up takes over a second. */
		.probe_type = PROBE_PREFER_ASYNCHRONOUS,
	},
	.probe = gsv1127x_probe,
	.remove = gsv1127x_remove,
};
module_i2c_driver(gsv1127x_driver);

MODULE_DESCRIPTION("GScoolink GSV1127x HDMI to CSI-2 receiver (SecureKVM)");
MODULE_LICENSE("GPL");
