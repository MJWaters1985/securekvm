#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Write a Rockchip resource image (RSCE), the format U-Boot reads the
kernel device tree (rk-kernel.dtb) and boot logos from.

    mkresource.py OUT NAME=FILE [NAME=FILE ...]

Layout (as written by Rockchip's resource_tool): one 512-byte header block,
one 512-byte table entry per file (tag, 220-byte name, SHA-1 in a 32-byte
slot, hash length, data block offset, data size), then each file padded to
512 bytes.
"""
import hashlib
import struct
import sys

BLK = 512


def pad(b):
    return b + b"\0" * (-len(b) % BLK)


def main():
    out, items = sys.argv[1], [a.split("=", 1) for a in sys.argv[2:]]
    if not items or any(len(i) != 2 or not i[0] for i in items):
        sys.exit(__doc__)
    datas = [open(path, "rb").read() for _, path in items]
    n = len(items)
    hdr = b"RSCE" + struct.pack("<HHBBBxI", 0, 0, 1, 1, 1, n)
    table, blobs = b"", b""
    off = 1 + n  # first data block follows the header and the table
    for (name, _), data in zip(items, datas):
        nb = name.encode()
        if len(nb) >= 220:
            sys.exit(f"name too long: {name}")
        digest = hashlib.sha1(data).digest()
        table += pad(b"ENTR" + nb.ljust(220, b"\0") + digest.ljust(32, b"\0")
                     + struct.pack("<III", len(digest), off, len(data)))
        blobs += pad(data)
        off += len(pad(data)) // BLK
    with open(out, "wb") as f:
        f.write(pad(hdr) + table + blobs)


if __name__ == "__main__":
    main()
