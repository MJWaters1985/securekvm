#!/usr/bin/env python3
"""Decode a Rockchip v2 ID block ("RKNS") and verify its per-image hashes.

  rkns-list.py AREA.bin [OUTDIR]

AREA.bin starts at eMMC sector 64. Layout follows U-Boot tools/rkcommon.c
(header0_info_v2 / image_entry). Prints each image's offset, size, stored
hash and computed sha256/sha512; optionally extracts the images.
Read-only; executes nothing from its input.
"""
import hashlib
import os
import struct
import sys

SECTOR = 512


def main():
    area = open(sys.argv[1], "rb").read()
    outdir = sys.argv[2] if len(sys.argv) > 2 else None
    if area[:4] != b"RKNS":
        sys.exit("no RKNS header")
    size_and_nimage, boot_flag = struct.unpack_from("<II", area, 8)
    nimage = size_and_nimage >> 16
    hdr_size = size_and_nimage & 0xFFFF
    hash_type = boot_flag & 0xF
    algo = {0: None, 1: "sha256", 2: "sha512"}.get(hash_type, f"unknown({hash_type})")
    print(f"RKNS header_size={hdr_size} images={nimage} boot_flag=0x{boot_flag:x} hash={algo}")
    if not 0 < nimage <= 4:
        sys.exit("implausible image count")
    base = 120  # 4 magic + 4 reserved + 4 size_and_nimage + 4 boot_flag + 104 reserved
    ok = True
    for i in range(nimage):
        e = base + i * 88
        size_and_off, address, flag, counter = struct.unpack_from("<IIII", area, e)
        stored = area[e + 24:e + 88]
        off = (size_and_off & 0xFFFF) * SECTOR
        size = (size_and_off >> 16) * SECTOR
        data = area[off:off + size]
        line = f"  image{i} off=0x{off:x} size={size} addr=0x{address:x} flag=0x{flag:x}"
        if algo in ("sha256", "sha512"):
            h = hashlib.new(algo, data).digest()
            match = stored[:len(h)] == h
            ok &= match
            line += f" {algo}={h.hex()[:32]}... stored-hash {'OK' if match else 'MISMATCH'}"
        else:
            line += f" sha256={hashlib.sha256(data).hexdigest()}"
        print(line)
        if outdir:
            os.makedirs(outdir, exist_ok=True)
            with open(os.path.join(outdir, f"image{i}.bin"), "wb") as o:
                o.write(data)
    print("RESULT:", "header hashes consistent" if ok else "HASH MISMATCH")


if __name__ == "__main__":
    main()
