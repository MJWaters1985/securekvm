#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Print the kernel inside an XZ-compressed ARM zImage (check-image.sh looks
for the built-in command line in it):  zimage-unpack.py IMAGE > vmlinux"""
import lzma
import sys

data = open(sys.argv[1], "rb").read()
if data[0x24:0x28] != b"\x18\x28\x6f\x01":
    sys.exit(f"{sys.argv[1]}: not an ARM zImage")
at = data.find(b"\xfd7zXZ\x00")
while at >= 0:
    try:
        sys.stdout.buffer.write(lzma.LZMADecompressor(lzma.FORMAT_XZ).decompress(data[at:]))
        sys.exit(0)
    except lzma.LZMAError:
        at = data.find(b"\xfd7zXZ\x00", at + 1)
sys.exit(f"{sys.argv[1]}: no XZ-compressed kernel in it")
