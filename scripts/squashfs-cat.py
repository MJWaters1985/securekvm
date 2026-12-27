#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Print one small file from a squashfs (v4) image, reading it in Python.

    squashfs-cat.py <image> <path>      e.g. rootfs.img /etc/version

The uninstaller uses it to read RK_MODEL from GL's stock root filesystem, so
it never writes one board's stock firmware to the other board. Needs only the
standard library for gzip, xz and lzma images; zstd ones (the RM1's stock
firmware) need Python 3.14 or the zstd program. Follows symlinks inside the
image; files up to 1 MiB.
"""
import lzma
import shutil
import struct
import subprocess
import sys
import zlib

MAX_FILE = 1 << 20


def unzstd(b):
    try:
        from compression import zstd  # Python 3.14
        return zstd.decompress(b)
    except ImportError:
        pass
    if not shutil.which("zstd"):
        raise ValueError("this image needs Python 3.14 or the zstd program")
    return subprocess.run(["zstd", "-dcq"], input=b, stdout=subprocess.PIPE, check=True).stdout


class Squash:
    def __init__(self, path):
        self.f = open(path, "rb")
        sb = self.read(0, 96)
        (magic, _inodes, _mtime, self.block_size, _frags, comp, _blog, _flags,
         _ids, major, _minor, self.root, _used, _idt, _xat, self.inode_table,
         self.dir_table, self.frag_table, _exp) = struct.unpack("<IIIIIHHHHHHQQQQQQQQ", sb)
        if magic != 0x73717368 or major != 4:
            raise ValueError("not a squashfs 4 image")
        if not 4096 <= self.block_size <= 1 << 20:
            raise ValueError("bad block size")
        self.decompress = {
            1: zlib.decompress,
            2: lambda b: lzma.decompress(b, format=lzma.FORMAT_ALONE),
            4: lambda b: lzma.decompress(b, format=lzma.FORMAT_XZ),
            6: unzstd,
        }.get(comp)
        if self.decompress is None:
            raise ValueError(f"unsupported compression {comp}")

    def read(self, pos, n):
        self.f.seek(pos)
        b = self.f.read(n)
        if len(b) != n:
            raise ValueError("image truncated")
        return b

    def meta(self, table, block, offset, n):
        """n bytes of the metadata stream at table+block, offset."""
        out, pos = b"", table + block
        while len(out) < offset + n:
            (hdr,) = struct.unpack("<H", self.read(pos, 2))
            size = hdr & 0x7FFF
            data = self.read(pos + 2, size)
            out += data if hdr & 0x8000 else self.decompress(data)
            pos += 2 + size
            if len(out) > offset + n + 16384:
                break
        if len(out) < offset + n:
            raise ValueError("metadata truncated")
        return out[offset:offset + n]

    def inode(self, ref):
        block, offset = ref >> 16, ref & 0xFFFF
        raw = self.meta(self.inode_table, block, offset, 16 + 64 + 4096)
        (typ,) = struct.unpack_from("<H", raw)
        return typ, raw[16:]

    def listdir(self, ref):
        typ, b = self.inode(ref)
        if typ == 1:
            start, _links, size, offset, _parent = struct.unpack_from("<IIHHI", b)
        elif typ == 8:
            _links, size, start, _parent, _idx, offset = struct.unpack_from("<IIIIHH", b)
        else:
            raise NotADirectoryError
        data = self.meta(self.dir_table, start, offset, max(size - 3, 0))
        entries, p = {}, 0
        while p < len(data):
            count, iblock, _ino = struct.unpack_from("<III", data, p)
            p += 12
            for _ in range(count + 1):
                off, _delta, _t, nsize = struct.unpack_from("<HhHH", data, p)
                name = data[p + 8:p + 9 + nsize]
                p += 9 + nsize
                entries[name.decode(errors="replace")] = iblock << 16 | off
        return entries

    def fragment(self, index):
        (ptr,) = struct.unpack("<Q", self.read(self.frag_table + index // 512 * 8, 8))
        start, size, _ = struct.unpack("<QII", self.meta(ptr, 0, index % 512 * 16, 16))
        return self.block(start, size)

    def block(self, start, size):
        if size == 0:
            return b"\0" * self.block_size
        n = size & 0xFFFFFF
        data = self.read(start, n)
        return data if size & 0x1000000 else self.decompress(data)

    def file(self, typ, b):
        if typ == 2:
            start, frag, frag_off, size = struct.unpack_from("<IIII", b)
            b = b[16:]
        elif typ == 9:
            start, size, _sparse, _links, frag, frag_off, _x = struct.unpack_from("<QQQIIII", b)
            b = b[40:]
        else:
            raise ValueError("not a regular file")
        if size > MAX_FILE:
            raise ValueError("file too large")
        whole = size // self.block_size if frag != 0xFFFFFFFF else -(-size // self.block_size)
        out, pos = b"", start
        for i in range(whole):
            (bsize,) = struct.unpack_from("<I", b, 4 * i)
            out += self.block(pos, bsize)
            pos += bsize & 0xFFFFFF
        if frag != 0xFFFFFFFF:
            out += self.fragment(frag)[frag_off:frag_off + size - len(out)]
        return out[:size]

    def cat(self, path):
        parts, ref, hops = [p for p in path.split("/") if p], self.root, 0
        stack = [self.root]
        while parts:
            name = parts.pop(0)
            if name == ".":
                continue
            if name == "..":
                if len(stack) > 1:
                    stack.pop()
                ref = stack[-1]
                continue
            entries = self.listdir(ref)
            if name not in entries:
                raise ValueError("no such file")
            ref = entries[name]
            typ, b = self.inode(ref)
            if typ in (3, 10):  # symlink: resolve it inside the image
                hops += 1
                if hops > 16:
                    raise ValueError("too many symlinks")
                _links, n = struct.unpack_from("<II", b)
                target = b[8:8 + n].decode(errors="replace")
                if target.startswith("/"):
                    stack = [self.root]
                parts = [p for p in target.split("/") if p] + parts
                ref = stack[-1]
            elif parts:
                stack.append(ref)
            else:
                return self.file(typ, b)
        raise IsADirectoryError(path)


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__.strip().splitlines()[2].strip())
    try:
        sys.stdout.buffer.write(Squash(sys.argv[1]).cat(sys.argv[2]))
    except (OSError, ValueError, struct.error, zlib.error, lzma.LZMAError,
            subprocess.CalledProcessError) as e:
        sys.exit(f"squashfs-cat: {sys.argv[2]}: {e}")


if __name__ == "__main__":
    main()
