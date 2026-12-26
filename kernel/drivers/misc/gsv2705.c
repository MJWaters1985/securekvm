// SPDX-License-Identifier: GPL-2.0-only
/*
 * GScoolink GSV2705 four-port HDMI switch and its USB routing (GL.iNet
 * GL-RM4PE)
 *
 * Written for SecureKVM. The GSV2705 runs its own firmware; this driver
 * powers it up, selects the HDMI input, and moves the KVM's USB device port
 * to the same computer: an RS2274 multiplexer (OE, SEL0, SEL1) routes the
 * USB data lines, and each port has a line that connects it (usb_host).
 * It never writes the chip's firmware.
 *
 * Registers (two address bytes, page 0xff):
 *   0xff05     selected HDMI input, 1-4
 *   0xff07     bits 0-3: a source is connected to input 1-4
 *   0xff3c/3d  chip ID, 0x2705
 *   0xff3e/3f  firmware version
 *
 * sysfs, root only (skvmd's privileged helper writes it):
 *   port      selected port, 1-4
 *   ports     one line per port: "<port> <hdmi> <usb>", 1 when a source
 *             is connected to its HDMI input / a computer to its USB port
 *   firmware  the chip's firmware version
 *   local_usb      the USB ports for a keyboard and mouse plugged into the
 *                  KVM itself: 1 on, 0 off
 *   local_monitor  the 5 V supply of the HDMI side: 1 on; 0 turns the output
 *                  for a monitor off and also stops the capture (the HDMI
 *                  receiver loses its input)
 *
 * Both are off until skvmd turns them on, so that a device with a PIN lock
 * isn't open while it starts.
 */

#include <linux/delay.h>
#include <linux/gpio/consumer.h>
#include <linux/i2c.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/of.h>

#define GSV2705_CHIP_ID		0x2705
#define REG_PAGE		0xff
#define REG_INPUT		0x05
#define REG_CONNECTED		0x07
#define REG_CHIP_ID		0x3c
#define REG_FW_VERSION		0x3e
#define PORTS			4

struct gsv2705 {
	struct i2c_client *client;
	struct mutex lock;		/* port and the switching lines */
	struct gpio_desc *reset, *pwdn, *pwdnn, *hdmi_en, *oe;
	struct gpio_descs *sel;		/* RS2274 SEL0, SEL1 */
	struct gpio_descs *usb_host;	/* connects port n's USB */
	struct gpio_descs *usb_detect;	/* a computer on port n's USB */
	struct gpio_descs *usb_local_host;
	struct gpio_desc *host_hub_reset, *otg_hub_reset;
	unsigned int port;		/* 1-4 */
	u8 fw[2];
};

static int gsv_read(struct gsv2705 *gsv, u8 reg, u8 *val, int n)
{
	u8 addr[2] = { REG_PAGE, reg };
	struct i2c_msg msgs[2] = {
		{ .addr = gsv->client->addr, .len = 2, .buf = addr },
		{ .addr = gsv->client->addr, .flags = I2C_M_RD, .len = n, .buf = val },
	};
	int ret = i2c_transfer(gsv->client->adapter, msgs, 2);

	return ret == 2 ? 0 : ret < 0 ? ret : -EIO;
}

static int gsv_write(struct gsv2705 *gsv, u8 reg, u8 val)
{
	u8 buf[3] = { REG_PAGE, reg, val };
	struct i2c_msg msg = { .addr = gsv->client->addr, .len = 3, .buf = buf };
	int ret = i2c_transfer(gsv->client->adapter, &msg, 1);

	return ret == 1 ? 0 : ret < 0 ? ret : -EIO;
}

static int gsv_chip_id(struct gsv2705 *gsv)
{
	u8 id[2];
	int ret = gsv_read(gsv, REG_CHIP_ID, id, 2);

	if (ret)
		return ret;
	if ((id[0] << 8 | id[1]) != GSV2705_CHIP_ID) {
		dev_err(&gsv->client->dev, "chip ID 0x%02x%02x, expected 0x%04x\n",
			id[0], id[1], GSV2705_CHIP_ID);
		return -ENODEV;
	}
	return 0;
}

static void gsv_reset(struct gsv2705 *gsv)
{
	gpiod_set_value_cansleep(gsv->reset, 1);
	usleep_range(1000, 1500);
	gpiod_set_value_cansleep(gsv->reset, 0);
	msleep(2000);	/* the chip's firmware starts; GL waits this long */
}

/* Switch HDMI and USB to port (1-4); called with the lock held. */
static int gsv_select(struct gsv2705 *gsv, unsigned int port)
{
	DECLARE_BITMAP(v, PORTS) = { 0 };
	int ret;

	/* Disconnect every computer's USB, as GL's firmware does, so none
	 * sees the device port while the multiplexer moves. */
	gpiod_set_array_value_cansleep(gsv->usb_host->ndescs, gsv->usb_host->desc,
				       gsv->usb_host->info, v);
	v[0] = (port - 1) & 3;	/* SEL0 = bit 0, SEL1 = bit 1 */
	gpiod_set_array_value_cansleep(gsv->sel->ndescs, gsv->sel->desc,
				       gsv->sel->info, v);
	ret = gsv_write(gsv, REG_INPUT, port);
	gpiod_set_value_cansleep(gsv->usb_host->desc[port - 1], 1);
	if (ret) {
		dev_err(&gsv->client->dev, "selecting HDMI input %u failed (%d)\n", port, ret);
		return ret;
	}
	gsv->port = port;
	return 0;
}

static ssize_t port_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);
	unsigned int port;

	mutex_lock(&gsv->lock);
	port = gsv->port;
	mutex_unlock(&gsv->lock);
	return sysfs_emit(buf, "%u\n", port);
}

static ssize_t port_store(struct device *dev, struct device_attribute *attr,
			  const char *buf, size_t count)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);
	unsigned int port;
	int ret;

	ret = kstrtouint(buf, 10, &port);
	if (ret)
		return ret;
	if (port < 1 || port > PORTS)
		return -EINVAL;
	mutex_lock(&gsv->lock);
	ret = gsv_select(gsv, port);
	mutex_unlock(&gsv->lock);
	if (!ret)
		dev_info(dev, "port %u\n", port);
	return ret ?: count;
}
static DEVICE_ATTR_RW(port);

static ssize_t ports_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);
	DECLARE_BITMAP(usb, PORTS) = { 0 };
	ssize_t n = 0;
	u8 hdmi;
	int i, ret;

	mutex_lock(&gsv->lock);
	ret = gsv_read(gsv, REG_CONNECTED, &hdmi, 1);
	if (!ret)
		ret = gpiod_get_array_value_cansleep(gsv->usb_detect->ndescs,
						     gsv->usb_detect->desc,
						     gsv->usb_detect->info, usb);
	mutex_unlock(&gsv->lock);
	if (ret)
		return ret;
	for (i = 0; i < PORTS; i++)
		n += sysfs_emit_at(buf, n, "%d %d %d\n", i + 1, !!(hdmi & BIT(i)),
				   test_bit(i, usb));
	return n;
}
static DEVICE_ATTR_RO(ports);

static ssize_t firmware_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);

	return sysfs_emit(buf, "%x.%x\n", gsv->fw[0], gsv->fw[1]);
}
static DEVICE_ATTR_RO(firmware);

/* Off drops the ports' two lines and holds the hub behind them in reset. The
 * KVM's own USB device port is not on that hub and stays connected.
 */
static ssize_t local_usb_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);

	return sysfs_emit(buf, "%d\n", gpiod_get_value_cansleep(gsv->usb_local_host->desc[0]));
}

static ssize_t local_usb_store(struct device *dev, struct device_attribute *attr,
			       const char *buf, size_t count)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);
	unsigned int i;
	bool on;
	int ret;

	ret = kstrtobool(buf, &on);
	if (ret)
		return ret;
	mutex_lock(&gsv->lock);
	/* Logical 1 is reset. */
	gpiod_set_value_cansleep(gsv->host_hub_reset, !on);
	for (i = 0; i < gsv->usb_local_host->ndescs; i++)
		gpiod_set_value_cansleep(gsv->usb_local_host->desc[i], on);
	mutex_unlock(&gsv->lock);
	dev_info(dev, "local USB %s\n", on ? "on" : "off");
	return count;
}
static DEVICE_ATTR_RW(local_usb);

static ssize_t local_monitor_show(struct device *dev, struct device_attribute *attr, char *buf)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);

	return sysfs_emit(buf, "%d\n", gpiod_get_value_cansleep(gsv->hdmi_en));
}

static ssize_t local_monitor_store(struct device *dev, struct device_attribute *attr,
				   const char *buf, size_t count)
{
	struct gsv2705 *gsv = dev_get_drvdata(dev);
	bool on;
	int ret;

	ret = kstrtobool(buf, &on);
	if (ret)
		return ret;
	mutex_lock(&gsv->lock);
	gpiod_set_value_cansleep(gsv->hdmi_en, on);
	mutex_unlock(&gsv->lock);
	dev_info(dev, "local monitor %s\n", on ? "on" : "off");
	return count;
}
static DEVICE_ATTR_RW(local_monitor);

static struct attribute *gsv2705_attrs[] = {
	&dev_attr_port.attr,
	&dev_attr_ports.attr,
	&dev_attr_firmware.attr,
	&dev_attr_local_usb.attr,
	&dev_attr_local_monitor.attr,
	NULL
};
ATTRIBUTE_GROUPS(gsv2705);

static struct gpio_descs *get_array(struct device *dev, const char *con,
				    enum gpiod_flags flags, unsigned int n)
{
	struct gpio_descs *d = devm_gpiod_get_array(dev, con, flags);

	if (!IS_ERR(d) && d->ndescs != n) {
		dev_err(dev, "%s-gpios: %u lines, expected %u\n", con, d->ndescs, n);
		return ERR_PTR(-EINVAL);
	}
	return d;
}

static int gsv2705_probe(struct i2c_client *client)
{
	struct device *dev = &client->dev;
	struct gsv2705 *gsv;
	int ret;

	gsv = devm_kzalloc(dev, sizeof(*gsv), GFP_KERNEL);
	if (!gsv)
		return -ENOMEM;
	gsv->client = client;
	mutex_init(&gsv->lock);
	i2c_set_clientdata(client, gsv);

	/* Line polarity is in the device tree; values here are logical. */
	gsv->reset = devm_gpiod_get(dev, "reset", GPIOD_OUT_HIGH);
	gsv->pwdn = devm_gpiod_get(dev, "pwdn", GPIOD_OUT_LOW);
	gsv->pwdnn = devm_gpiod_get(dev, "pwdnn", GPIOD_OUT_LOW);
	gsv->hdmi_en = devm_gpiod_get(dev, "hdmi_en", GPIOD_OUT_LOW);
	gsv->oe = devm_gpiod_get(dev, "oe", GPIOD_OUT_HIGH);	/* multiplexer on */
	gsv->host_hub_reset = devm_gpiod_get_optional(dev, "usb_host_hub_reset", GPIOD_OUT_HIGH);
	gsv->otg_hub_reset = devm_gpiod_get_optional(dev, "usb_otg_hub_reset", GPIOD_OUT_LOW);
	gsv->sel = get_array(dev, "sel", GPIOD_OUT_LOW, 2);
	gsv->usb_host = get_array(dev, "usb_host", GPIOD_OUT_LOW, PORTS);
	gsv->usb_detect = get_array(dev, "usb_otg_detect", GPIOD_IN, PORTS);
	gsv->usb_local_host = get_array(dev, "usb_local_host", GPIOD_OUT_LOW, 2);
	if (IS_ERR(gsv->reset) || IS_ERR(gsv->pwdn) || IS_ERR(gsv->pwdnn) ||
	    IS_ERR(gsv->hdmi_en) || IS_ERR(gsv->oe) || IS_ERR(gsv->host_hub_reset) ||
	    IS_ERR(gsv->otg_hub_reset) || IS_ERR(gsv->sel) || IS_ERR(gsv->usb_host) ||
	    IS_ERR(gsv->usb_detect) || IS_ERR(gsv->usb_local_host))
		return dev_err_probe(dev, -EINVAL, "missing or busy GPIO lines\n");

	/* GL's sequence: 3.3 V rail, 1.2 V rail, release reset. */
	gpiod_set_value_cansleep(gsv->pwdn, 1);
	usleep_range(1000, 2000);
	gpiod_set_value_cansleep(gsv->pwdnn, 1);
	usleep_range(1000, 2000);
	gpiod_set_value_cansleep(gsv->reset, 0);
	/* The chip's firmware needs about a second before it answers (it
	 * reads zeros until then). */
	usleep_range(1000000, 1500000);

	ret = gsv_chip_id(gsv);
	if (ret) {
		gsv_reset(gsv);
		ret = gsv_chip_id(gsv);
		if (ret)
			return dev_err_probe(dev, ret, "no GSV2705\n");
	}
	if (!gsv_read(gsv, REG_FW_VERSION, gsv->fw, 2))
		dev_info(dev, "GSV2705 firmware %x.%x\n", gsv->fw[0], gsv->fw[1]);

	mutex_lock(&gsv->lock);
	ret = gsv_select(gsv, 1);
	mutex_unlock(&gsv->lock);
	return ret;
}

static const struct of_device_id gsv2705_of_match[] = {
	{ .compatible = "gscoolink,gsv2705" },
	{ }
};
MODULE_DEVICE_TABLE(of, gsv2705_of_match);

static struct i2c_driver gsv2705_driver = {
	.driver = {
		.name = "gsv2705",
		.of_match_table = gsv2705_of_match,
		.dev_groups = gsv2705_groups,
		.probe_type = PROBE_PREFER_ASYNCHRONOUS,
	},
	.probe_new = gsv2705_probe,
};
module_i2c_driver(gsv2705_driver);

MODULE_DESCRIPTION("GScoolink GSV2705 HDMI switch and USB routing (SecureKVM)");
MODULE_LICENSE("GPL");
