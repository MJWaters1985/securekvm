#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Append a dm-verity hash tree to a root filesystem image.

    scripts/verity.py <image>   (prints the parameters as KEY=value lines)

The image becomes: the data (padded to 4 KiB blocks), then the hash tree
(dm-verity format 1, SHA-256, 4 KiB data and hash blocks, no superblock),
top level first, as the kernel's dm-verity target reads it. The salt is the
SHA-256 of the data, so the same image always gives the same tree.

The kernel command line then maps the partition through dm-verity
(dm-mod.create, see scripts/kernel-build.sh) with these parameters.
"""
import hashlib
import sys

BLOCK = 4096
DIGEST = 32
PER_BLOCK = BLOCK // DIGEST  # 128 hashes per hash block


def tree(data, salt):
    """Return (levels, root): levels[0] hashes the data, the last is one block."""
    def hash_blocks(buf):
        out = bytearray()
        for i in range(0, len(buf), BLOCK):
            out += hashlib.sha256(salt + buf[i:i + BLOCK]).digest()
        # pad the level to whole hash blocks
        if len(out) % BLOCK:
            out += bytes(BLOCK - len(out) % BLOCK)
        return bytes(out)

    levels = [hash_blocks(data)]
    while len(levels[-1]) > BLOCK:
        levels.append(hash_blocks(levels[-1]))
    root = hashlib.sha256(salt + levels[-1]).hexdigest()
    return levels, root


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__.strip().splitlines()[2].strip())
    path = sys.argv[1]
    with open(path, "rb") as f:
        data = f.read()
    if len(data) == 0:
        sys.exit("verity: empty image")
    if len(data) % BLOCK:
        data += bytes(BLOCK - len(data) % BLOCK)
    blocks = len(data) // BLOCK
    if blocks < 2:
        sys.exit("verity: image too small")
    salt = hashlib.sha256(data).digest()
    levels, root = tree(data, salt)
    image = data + b"".join(reversed(levels))  # top level first
    with open(path, "wb") as f:
        f.write(image)
    print(f"DATA_BLOCKS={blocks}")
    print(f"HASH_START={blocks}")  # in 4 KiB blocks, right after the data
    print(f"ROOT_HASH={root}")
    print(f"SALT={salt.hex()}")
    print(f"IMAGE_SIZE={len(image)}")
    print(f"IMAGE_SHA256={hashlib.sha256(image).hexdigest()}")


if __name__ == "__main__":
    main()
