// SPDX-License-Identifier: GPL-2.0-only
/*
 * AXS15205 display and touch controller keep-alive (GL.iNet GL-RM4PE front
 * screen)
 *
 * Written for SecureKVM. The AXS15205 drives the front panel and has a
 * touch controller with its own firmware on I2C. That firmware watches the
 * chip for faults (ESD); when it finds one the chip needs a pulse on its
 * touch reset line from the host, and without one the panel can stay lit
 * but black. This driver:
 *
 *   - waits for the controller's first answer: its touch side only runs
 *     once the kernel has set the panel up (U-Boot's setup is not enough;
 *     skvmd restarts the display once at start for this), so silence
 *     before that is not a fault;
 *   - asks the controller to report that it is alive (command 0x21), then
 *     expects an interrupt at least every MISSES checks (CHECK_MS apart);
 *   - reads every interrupt's 8-byte packet: a first byte of 0xa0, 0xb0
 *     or 0xc0 is the controller reporting a fault;
 *   - passes on touch reports as an input device (one finger, in the
 *     panel's own upright pixels), which skvmd's privileged helper reads.
 *     The keep-alive works the same without it;
 *   - pulses the touch reset when the controller reports a fault, stops
 *     answering, or cannot be reached, backing off when resets do not
 *     bring it back. skvmd then turns the display off and on, which sets
 *     the panel up again: on this board that, more than the touch reset,
 *     is what brings a silent controller back.
 *
 * It never writes the controller's firmware.
 *
 * I2C framing (address 0x3b):
 *   command   b5 ab 5a a5 00 <n+1> 00 00 00 00 00 <n bytes> 00
 *   read      b5 ab a5 5a 00 00 <len, big endian> 00 00 00, then read len
 *   register  5a a5 ab b5 00 00 <len, big endian> 00 <reg> 00, then read len
 *
 * Touch report, in the 8-byte packet (first byte 0):
 *   1 bits 0-3 fingers, bits 4-7 zero       4 bits 0-3, 5  y (0-639)
 *   2 bits 6-7 0 down, 1 up, 2 contact      6, 7           weight, area
 *     bits 0-3, 3  x (0-171)
 *
 * sysfs, root only: status ("key value" lines) for skvmd's privileged
 * helper, which shows it in the web settings and restarts the display
 * after a repair.
 */

#include <linux/delay.h>
#include <linux/gpio/consumer.h>
#include <linux/i2c.h>
#include <linux/input.h>
#include <linux/interrupt.h>
#include <linux/jiffies.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/of.h>
#include <linux/timekeeping.h>
#include <linux/workqueue.h>

#define CHECK_MS	500
#define FIRST_CHECK_MS	1000
#define MISSES		3	/* checks without a sign of life before a reset */
#define WRITE_FAILS	3	/* failed keep-alive requests before a reset */
#define PACKET		8
#define REG_FW_VERSION	0x89
#define CMD_ALIVE	0x21
#define PANEL_W		172
#define PANEL_H		640
#define EVENT_UP	1
#define EVENT_CONTACT	2
#define TOUCH_LOST_MS	1000	/* no report for this long: the finger is up */
#define MIN_BACKOFF_MS	2000
#define MAX_BACKOFF_MS	(10 * 60 * 1000)
/*
 * After a reset, time for the controller's firmware to start and for skvmd
 * to restart the display before silence counts again.
 */
#define SETTLE_MS	4000

struct axs15205 {
	struct i2c_client *client;
	struct gpio_desc *reset;
	struct delayed_work work;
	struct mutex lock;		/* the bus and everything below */
	bool armed;			/* alive reports requested */
	bool reset_pending;		/* a fault code arrived */
	bool alive;			/* a sign of life since the last reset */
	bool answered;			/* ever answered since probe */
	unsigned int misses, write_fails;
	unsigned int backoff_ms;
	unsigned long next_reset;	/* jiffies: no reset before this */
	unsigned long settled;		/* jiffies: the last reset has settled */
	unsigned int repairs;
	time64_t last_repair;		/* boot time, seconds */
	const char *last_reason;
	u8 last_code;
	int fw;				/* firmware version, or -1 */
	struct input_dev *input;	/* touch, or NULL */
	bool down;
	unsigned long last_touch;	/* jiffies */
	unsigned int touches;
	u8 touch_packet[PACKET];	/* the last report with a finger */
};

static int axs_send(struct axs15205 *axs, const u8 *buf, int len)
{
	int ret = i2c_master_send(axs->client, buf, len);

	return ret == len ? 0 : ret < 0 ? ret : -EIO;
}

static int axs_recv(struct axs15205 *axs, u8 *buf, int len)
{
	int ret = i2c_master_recv(axs->client, buf, len);

	return ret == len ? 0 : ret < 0 ? ret : -EIO;
}

static int axs_command(struct axs15205 *axs, u8 cmd)
{
	const u8 buf[] = { 0xb5, 0xab, 0x5a, 0xa5, 0x00, 0x02, 0, 0, 0, 0, 0, cmd, 0x00 };

	return axs_send(axs, buf, sizeof(buf));
}

static int axs_read_packet(struct axs15205 *axs, u8 *p)
{
	const u8 hdr[] = { 0xb5, 0xab, 0xa5, 0x5a, 0, 0, 0, PACKET, 0, 0, 0 };
	int ret = axs_send(axs, hdr, sizeof(hdr));

	return ret ? ret : axs_recv(axs, p, PACKET);
}

static int axs_read_reg(struct axs15205 *axs, u8 reg, u8 *val)
{
	const u8 hdr[] = { 0x5a, 0xa5, 0xab, 0xb5, 0, 0, 0, 1, 0, reg, 0 };
	int ret = axs_send(axs, hdr, sizeof(hdr));

	return ret ? ret : axs_recv(axs, val, 1);
}

/* The version register reads the same twice when it is valid. */
static void axs_read_version(struct axs15205 *axs)
{
	u8 a, b;

	if (!axs_read_reg(axs, REG_FW_VERSION, &a) && !axs_read_reg(axs, REG_FW_VERSION, &b) &&
	    a == b) {
		axs->fw = a;
		dev_info(&axs->client->dev, "AXS15205 firmware 0x%02x\n", a);
	}
}

static void axs_pulse(struct axs15205 *axs)
{
	gpiod_set_value_cansleep(axs->reset, 1);
	msleep(10);
	gpiod_set_value_cansleep(axs->reset, 0);
	msleep(170);	/* the controller restarts its firmware */
	axs->settled = jiffies + msecs_to_jiffies(SETTLE_MS);
}

static void axs_touch_up(struct axs15205 *axs)
{
	if (!axs->down)
		return;
	axs->down = false;
	input_report_key(axs->input, BTN_TOUCH, 0);
	input_sync(axs->input);
}

static void axs_touch(struct axs15205 *axs, const u8 *p)
{
	unsigned int fingers = p[1] & 0x0f, event = p[2] >> 6;
	unsigned int x = (p[2] & 0x0f) << 8 | p[3];
	unsigned int y = (p[4] & 0x0f) << 8 | p[5];

	if (!axs->input || p[0] || p[1] >> 4)
		return;		/* not a touch report */
	if (fingers)
		memcpy(axs->touch_packet, p, PACKET);
	if (!fingers || event == EVENT_UP) {
		axs_touch_up(axs);
		return;
	}
	if (event > EVENT_CONTACT || x >= PANEL_W || y >= PANEL_H)
		return;
	axs->last_touch = jiffies;
	input_report_abs(axs->input, ABS_X, x);
	input_report_abs(axs->input, ABS_Y, y);
	if (!axs->down) {
		axs->down = true;
		axs->touches++;
		input_report_key(axs->input, BTN_TOUCH, 1);
	}
	input_sync(axs->input);
}

/*
 * Pulse the touch reset (from the work only). The interrupt is disabled
 * first, outside the lock: disable_irq() waits for a running handler,
 * which takes the lock.
 */
static void axs_reset(struct axs15205 *axs, const char *reason)
{
	struct device *dev = &axs->client->dev;

	dev_warn_ratelimited(dev, "resetting the display controller: %s\n", reason);
	disable_irq(axs->client->irq);
	mutex_lock(&axs->lock);
	axs_touch_up(axs);
	axs_pulse(axs);

	/* No sign of life since the last reset: back off. */
	if (axs->repairs && !axs->alive)
		axs->backoff_ms = clamp_t(unsigned int, axs->backoff_ms * 2,
					  MIN_BACKOFF_MS, MAX_BACKOFF_MS);
	else
		axs->backoff_ms = 0;
	axs->next_reset = jiffies + msecs_to_jiffies(axs->backoff_ms);
	axs->repairs++;
	axs->last_repair = ktime_get_boottime_seconds();
	axs->last_reason = reason;
	axs->armed = false;
	axs->reset_pending = false;
	axs->alive = false;
	axs->misses = 0;
	axs->write_fails = 0;
	mutex_unlock(&axs->lock);
	enable_irq(axs->client->irq);
}

static void axs_check(struct work_struct *work)
{
	struct axs15205 *axs = container_of(to_delayed_work(work), struct axs15205, work);
	const char *reason = NULL;

	mutex_lock(&axs->lock);
	if (axs->down && time_after(jiffies, axs->last_touch + msecs_to_jiffies(TOUCH_LOST_MS)))
		axs_touch_up(axs);
	if (axs->reset_pending) {
		reason = "the controller reported a fault";
	} else if (!axs->armed) {
		if (!axs_command(axs, CMD_ALIVE)) {
			axs->armed = true;
			axs->answered = true;
			axs->write_fails = 0;
			axs->misses = 0;
			if (axs->fw < 0)
				axs_read_version(axs);
		} else if (axs->answered && time_after(jiffies, axs->settled) &&
			   ++axs->write_fails >= WRITE_FAILS) {
			reason = "the controller does not answer on I2C";
		}
	} else if (++axs->misses >= MISSES) {
		reason = "the controller stopped reporting";
	}
	if (reason && time_before(jiffies, axs->next_reset))
		reason = NULL;	/* backing off */
	mutex_unlock(&axs->lock);
	if (reason)
		axs_reset(axs, reason);
	schedule_delayed_work(&axs->work, msecs_to_jiffies(CHECK_MS));
}

static irqreturn_t axs_irq(int irq, void *data)
{
	struct axs15205 *axs = data;
	u8 p[PACKET];

	mutex_lock(&axs->lock);
	axs->misses = 0;
	axs->alive = true;
	axs->answered = true;
	if (!axs_read_packet(axs, p)) {
		if (p[0] == 0xa0 || p[0] == 0xb0 || p[0] == 0xc0) {
			axs->last_code = p[0];
			axs->reset_pending = true;
			mod_delayed_work(system_wq, &axs->work, 0);
		} else {
			axs_touch(axs, p);
		}
	}
	mutex_unlock(&axs->lock);
	return IRQ_HANDLED;
}

static ssize_t status_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct axs15205 *axs = dev_get_drvdata(dev);
	const char *state;
	int n;

	mutex_lock(&axs->lock);
	if (!axs->answered)
		state = "starting";
	else if (axs->armed && axs->misses < 2)
		state = "ok";
	else
		state = "no answer";
	n = sysfs_emit(buf, "state %s\nrepairs %u\n", state, axs->repairs);
	if (axs->fw > 0)	/* 0: the firmware does not report one */
		n += sysfs_emit_at(buf, n, "firmware 0x%02x\n", axs->fw);
	if (axs->repairs)
		n += sysfs_emit_at(buf, n, "last_repair %lld\nlast_reason %s\n",
				   (long long)axs->last_repair, axs->last_reason);
	if (axs->last_code)
		n += sysfs_emit_at(buf, n, "last_code 0x%02x\n", axs->last_code);
	if (axs->touches)
		n += sysfs_emit_at(buf, n, "touches %u\ntouch_packet %*phN\n",
				   axs->touches, PACKET, axs->touch_packet);
	mutex_unlock(&axs->lock);
	return n;
}
static DEVICE_ATTR_ADMIN_RO(status);

static struct attribute *axs15205_attrs[] = {
	&dev_attr_status.attr,
	NULL
};
ATTRIBUTE_GROUPS(axs15205);

static void axs_stop(void *data)
{
	struct axs15205 *axs = data;

	/* No new work from the interrupt, then none from the work itself. */
	disable_irq(axs->client->irq);
	cancel_delayed_work_sync(&axs->work);
}

/* Touch is an extra: without it the keep-alive still runs. */
static void axs_add_input(struct axs15205 *axs)
{
	struct device *dev = &axs->client->dev;
	struct input_dev *input = devm_input_allocate_device(dev);
	int ret = -ENOMEM;

	if (input) {
		input->name = "SecureKVM front touch";
		input->id.bustype = BUS_I2C;
		input_set_capability(input, EV_KEY, BTN_TOUCH);
		input_set_abs_params(input, ABS_X, 0, PANEL_W - 1, 0, 0);
		input_set_abs_params(input, ABS_Y, 0, PANEL_H - 1, 0, 0);
		ret = input_register_device(input);
	}
	if (ret)
		dev_warn(dev, "no touch input: %d\n", ret);
	else
		axs->input = input;
}

static int axs15205_probe(struct i2c_client *client)
{
	struct device *dev = &client->dev;
	struct axs15205 *axs;
	int ret;

	if (client->irq <= 0)
		return dev_err_probe(dev, -EINVAL, "no interrupt\n");
	axs = devm_kzalloc(dev, sizeof(*axs), GFP_KERNEL);
	if (!axs)
		return -ENOMEM;
	axs->client = client;
	axs->fw = -1;
	mutex_init(&axs->lock);
	INIT_DELAYED_WORK(&axs->work, axs_check);
	i2c_set_clientdata(client, axs);

	axs->reset = devm_gpiod_get(dev, "reset", GPIOD_OUT_LOW);
	if (IS_ERR(axs->reset))
		return dev_err_probe(dev, PTR_ERR(axs->reset), "reset line\n");
	/* Before the interrupt, so it is freed after it. */
	axs_add_input(axs);
	/* The line is released: the controller keeps running. */
	ret = devm_request_threaded_irq(dev, client->irq, NULL, axs_irq, IRQF_ONESHOT,
					"axs15205", axs);
	if (ret)
		return dev_err_probe(dev, ret, "interrupt\n");
	/* Registered after the interrupt, so it runs before it is freed. */
	ret = devm_add_action_or_reset(dev, axs_stop, axs);
	if (ret)
		return ret;
	schedule_delayed_work(&axs->work, msecs_to_jiffies(FIRST_CHECK_MS));
	return 0;
}

static const struct of_device_id axs15205_of_match[] = {
	{ .compatible = "axs,axs15205" },
	{ }
};
MODULE_DEVICE_TABLE(of, axs15205_of_match);

static struct i2c_driver axs15205_driver = {
	.driver = {
		.name = "axs15205",
		.of_match_table = axs15205_of_match,
		.dev_groups = axs15205_groups,
	},
	.probe_new = axs15205_probe,
};
module_i2c_driver(axs15205_driver);

MODULE_DESCRIPTION("AXS15205 display controller keep-alive (SecureKVM)");
MODULE_LICENSE("GPL");
