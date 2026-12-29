#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Make the file that takes a GL-RMQ1 back to GL.iNet's firmware 1.8.7.

  rmq1-stock-axp.py <GL's 1.8.7 USB recovery file .axp> <out.axp>

GL.iNet's file also carries an image for the `factory` area, which holds data
of each single device. axdl-cli writes every image in a file, so with GL's own
file a device loses that data. This leaves `factory` and the first two loader
areas out, and adds the bootloader's settings, which SecureKVM's installer
changes (`bootable`). Everything else is copied unchanged from GL's file.
How to use the result: docs/RECOVERY.md. Needs only Python 3.11 or newer.
"""
import hashlib
import re
import struct
import sys
import zipfile
import zlib

# glkvm-RMQ1-nand-1.8.7-1122-1795337617.axp
GL_SHA256 = "59912dc806e8432c5d7831b8e710446ca386095572aa32b28ffed5758cb7e066"
TOOL = ["INIT", "EIP", "FDL1", "FDL2"]  # what runs on the chip while writing
AREAS = ["UBOOT", "LOGO", "DTB", "KERNEL", "RECOVERY", "MEDIA", "ROOTFS"]

PARTS = ("mtdparts=spi4.0:1M(spl),512K(ddrinit),1M(uboot),512K(env),2M(logo),1M(factory),"
         "512K(dtb),12M(kernel),12M(recovery),60M(media),415M(rootfs)")
SETTINGS = [  # as 1.8.7 itself keeps them
    "baudrate=115200",
    "bootable=normal",
    "bootargs=mem=416M console=ttyS0,115200n8 loglevel=8 earlycon=uart8250,mmio32,0x4880000 "
    "board_id=0xb,boot_reason=0x11,noinitrd root=/dev/ubiblock0_0 ro rootfstype=squashfs "
    "ubi.mtd=11,4096 ubi.block=0,rootfs init=/linuxrc " + PARTS + " logomode=vo0@dsi_dpi_video",
    "bootcmd=axera_boot",
    "bootdelay=0",
    "clear_config=0",
    "fdtcontroladdr=4edfc680",
    "mtddevname=spl",
    "mtddevnum=0",
    "mtdids=nand0=spi4.0",
    "mtdparts=" + PARTS,
    "none=1",
    "partition=nand0,0",
    "save_config=0",
    "stderr=serial",
    "stdin=serial",
    "stdout=serial",
]
ENV_SIZE = 512 * 1024
ENV_FILE = "env-stock.img"


def environment():
    body = b"\0".join(s.encode() for s in SETTINGS).ljust(ENV_SIZE - 4, b"\0")
    return struct.pack("<I", zlib.crc32(body)) + body


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    src, out = sys.argv[1:]
    with open(src, "rb") as f:
        if hashlib.file_digest(f, "sha256").hexdigest() != GL_SHA256:
            sys.exit(f"{src} is not GL.iNet's 1.8.7 USB recovery file (its SHA-256 is another one)")
    with zipfile.ZipFile(src) as gl, zipfile.ZipFile(out, "x", zipfile.ZIP_DEFLATED) as z:
        (xml,) = [n for n in gl.namelist() if n.endswith(".xml")]
        files = []

        def image(m):
            block = m.group(0)
            name = re.search(r'name="(\w+)"', block).group(1)
            if name not in TOOL + AREAS:
                return ""
            file = re.search(r"<File>([^<]+)</File>", block)
            if file:
                files.append(file.group(1))
            if name != "RECOVERY":
                return block
            env = (block.replace("RECOVERY", "ENV").replace('id="recovery"', 'id="env"')
                   .replace(file.group(1), ENV_FILE).replace("recovery image", "env image"))
            return block + env

        text = re.sub(r"[ \t]*<Img .*?</Img>\n?", image, gl.read(xml).decode(), flags=re.S)
        written = {b for b in re.findall(r'<Block id="(\w+)"', text)}
        if written != {a.lower() for a in AREAS} | {"env"}:
            sys.exit(f"unexpected areas: {sorted(written)}")
        z.writestr(xml, text)
        for name in files:
            z.writestr(name, gl.read(name))
        z.writestr(ENV_FILE, environment())
    print(f"{out}: writes {', '.join(sorted(written))}; never factory")


if __name__ == "__main__":
    main()
