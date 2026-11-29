#!/usr/bin/env python3
"""Check whether a device's on-eMMC first-stage loader matches an official
Rockchip MiniLoaderAll.bin.

  rkloader-match.py MiniLoaderAll.bin DEVICE_AREA.bin

DEVICE_AREA.bin is the raw eMMC from sector 64 (where the boot ROM looks for
the ID block) up to the first partition. The loader's FlashData (DRAM init) and
FlashBoot (SPL) payloads are written there, either raw or RC4-scrambled per
512-byte sector with Rockchip's public key. This script looks for every
payload in both forms and reports where (and whether) each one was found
intact. Read-only; executes nothing from its inputs.
"""
import struct
import sys

RK_RC4_KEY = bytes([124, 78, 3, 4, 85, 5, 9, 7, 45, 44, 123, 56, 23, 13, 23, 17])


def rc4(data, key=RK_RC4_KEY):
    s = list(range(256))
    j = 0
    for i in range(256):
        j = (j + s[i] + key[i % len(key)]) & 0xFF
        s[i], s[j] = s[j], s[i]
    i = j = 0
    out = bytearray(len(data))
    for n, b in enumerate(data):
        i = (i + 1) & 0xFF
        j = (j + s[i]) & 0xFF
        s[i], s[j] = s[j], s[i]
        out[n] = b ^ s[(s[i] + s[j]) & 0xFF]
    return bytes(out)


def rc4_sectors(data):
    return b"".join(rc4(data[o:o + 512]) for o in range(0, len(data), 512))


def entries(ldr):
    if ldr[:4] not in (b"BOOT", b"LDR "):
        sys.exit("not a Rockchip loader")
    # header: tag4 size2 ver4 merger4 time7 chip4 | 471: num1 off4 size1 | 472: num1 off4 size1 | loader: num1 off4 size1 | sign1 rc4flag1
    p = 4 + 2 + 4 + 4 + 7 + 4
    groups = []
    for kind in ("471", "472", "loader"):
        num, off, size = struct.unpack_from("<BIB", ldr, p)
        groups.append((kind, num, off, size))
        p += 6
    sign_flag, rc4_flag = ldr[p], ldr[p + 1]
    out = []
    for kind, num, off, size in groups:
        for k in range(num):
            e = off + k * size
            name = ldr[e + 5:e + 45].decode("utf-16-le", errors="replace").split("\0")[0]
            data_off, data_size = struct.unpack_from("<II", ldr, e + 45)
            out.append((kind, name, ldr[data_off:data_off + data_size]))
    return out, sign_flag, rc4_flag


def main():
    ldr = open(sys.argv[1], "rb").read()
    area = open(sys.argv[2], "rb").read()
    parts, sign_flag, rc4_flag = entries(ldr)
    print(f"loader sign_flag={sign_flag} rc4_flag={rc4_flag}")
    ok = True
    for kind, name, data in parts:
        if kind != "loader":
            print(f"  {kind:6s} {name:12s} {len(data):7d} bytes  (USB-download only, not written to eMMC)")
            continue
        # The payload as stored in the .bin may itself be RC4-scrambled; try every combination.
        cands = {"raw": data, "rc4(sectors)": rc4_sectors(data)}
        found = None
        for label, c in cands.items():
            probe = c[:4096]
            pos = area.find(probe)
            if pos >= 0 and area[pos:pos + len(c)] == c:
                found = (label, pos)
                break
            if pos >= 0:
                found = (label + " PREFIX ONLY - CONTENT DIFFERS", pos)
        if found and "DIFFERS" not in found[0]:
            print(f"  loader {name:12s} {len(data):7d} bytes  MATCH at area+0x{found[1]:x} ({found[0]})")
        else:
            ok = False
            print(f"  loader {name:12s} {len(data):7d} bytes  NOT FOUND intact{(' - ' + found[0]) if found else ''}")
    print("RESULT:", "first-stage loader matches the official image" if ok else "MISMATCH or unknown layout - investigate")


if __name__ == "__main__":
    main()
