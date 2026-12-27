#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Check that a build's pieces belong together before they are packed
# (release-dir.sh, make-bundle.sh): the root filesystem is the one its
# dm-verity parameters describe, and both boot images carry its root hash
# (each kernel mounts only that root filesystem).
#   scripts/check-image.sh out/<board>
set -eu
O=${1:?usage: check-image.sh out/<board>}
die() { echo "check-image: $*" >&2; exit 1; }
for f in rootfs.squashfs boot-a.img boot-b.img verity; do
	[ -s "$O/$f" ] || die "$O/$f missing (build with scripts/build-image.sh)"
done
v() { sed -n "s/^$1=//p" "$O/verity"; }
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }
root=$(v ROOT_HASH)
echo "$root" | grep -qxE '[0-9a-f]{64}' || die "$O/verity has no root hash"
[ "$(sha "$O/rootfs.squashfs")" = "$(v IMAGE_SHA256)" ] ||
	die "$O/rootfs.squashfs is not the root filesystem $O/verity describes (rebuild)"
# The boot image, and the kernel inside when it is compressed (RM1: gzip).
kernel_bytes() {
	cat "$1"
	python3 -I -c '
import sys, zlib
b = open(sys.argv[1], "rb").read()
i = b.find(b"\x1f\x8b\x08")
while i >= 0:
    try:
        d = zlib.decompressobj(31).decompress(b[i:])
        if len(d) > 1 << 20:
            sys.stdout.buffer.write(d)
            break
    except zlib.error:
        pass
    i = b.find(b"\x1f\x8b\x08", i + 1)
' "$1"
}
for s in a b; do
	[ "$(kernel_bytes "$O/boot-$s.img" | LC_ALL=C grep -ac "verity 1 [^ ]* [^ ]* 4096 4096 [0-9]* [0-9]* sha256 $root ")" -gt 0 ] ||
		die "$O/boot-$s.img is not built for this root filesystem (rebuild)"
done
