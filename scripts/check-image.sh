#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Check that a build's pieces belong together before they are packed
# (release-dir.sh, make-bundle.sh): the root filesystem is the one its
# dm-verity parameters describe, and both boot images carry its root hash
# (each kernel mounts only that root filesystem).
#   scripts/check-image.sh out/<board>
set -eu
D=$(dirname "$0")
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
# The GL-RMQ1's boot image is a compressed kernel.
kernel() {
	case "$(sed -n 's/^SECUREKVM_BOARD=//p' "$O/securekvm-release" 2>/dev/null)" in
	rmq1) python3 -I "$D"/zimage-unpack.py "$1" ;;
	*) cat "$1" ;;
	esac
}
for s in a b; do
	[ "$(kernel "$O/boot-$s.img" | LC_ALL=C grep -ca "verity 1 [^ ]* [^ ]* 4096 4096 [0-9]* [0-9]* sha256 $root ")" -ge 1 ] ||
		die "$O/boot-$s.img is not built for this root filesystem (rebuild)"
done
