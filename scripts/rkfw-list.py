#!/usr/bin/env python3
"""List (and optionally extract) the parts of a Rockchip RKFW update image.

Read-only parser for vendor images; it never executes anything from them.
  rkfw-list.py IMAGE [OUTDIR]
Prints: name, size, sha256 of each part (and of the embedded loader).
"""
import hashlib
import os
import struct
import sys


def sha(data):
    return hashlib.sha256(data).hexdigest()


def main():
    path = sys.argv[1]
    outdir = sys.argv[2] if len(sys.argv) > 2 else None
    with open(path, "rb") as f:
        fw = f.read()
    if fw[:4] != b"RKFW":
        sys.exit("not an RKFW image")
    loader_off, loader_len, img_off, img_len = struct.unpack_from("<IIII", fw, 25)
    print(f"loader   off=0x{loader_off:x} len={loader_len} sha256={sha(fw[loader_off:loader_off + loader_len])}")
    af = fw[img_off:img_off + img_len]
    if af[:4] != b"RKAF":
        sys.exit("no RKAF payload at expected offset")
    model = af[8:42].split(b"\0")[0].decode(errors="replace")
    nparts = struct.unpack_from("<I", af, 136)[0]
    print(f"RKAF model={model!r} parts={nparts}")
    if not 0 < nparts < 64:
        sys.exit("implausible part count")
    for i in range(nparts):
        e = 140 + i * 112
        name = af[e:e + 32].split(b"\0")[0].decode(errors="replace")
        fname = af[e + 32:e + 92].split(b"\0")[0].decode(errors="replace")
        _nand_size, pos, nand_addr, _padded, size = struct.unpack_from("<IIIII", af, e + 92)
        data = af[pos:pos + size]
        if len(data) != size:
            print(f"  {name:12s} truncated")
            continue
        print(f"  {name:12s} file={fname:28s} nand_addr=0x{nand_addr:08x} size={size:10d} sha256={sha(data)}")
        if outdir and size:
            os.makedirs(outdir, exist_ok=True)
            safe = "".join(c for c in name if c.isalnum() or c in "-_") or f"part{i}"
            with open(os.path.join(outdir, safe + ".img"), "wb") as o:
                o.write(data)


if __name__ == "__main__":
    main()
