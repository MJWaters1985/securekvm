#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Compare two builds of the same source, e.g. your own build with a
# published release, or two builders' outputs:
#   scripts/repro-check.sh <build-or-release-dir> <build-or-release-dir>
# Each is an out/<board> folder (build-image.sh) or a release folder
# (release-dir.sh). Both must be built from the same commit with the same
# SOURCE_DATE_EPOCH (scripts/in-container.sh takes it from the commit).
# Exits non-zero if any image file differs.
set -eu
[ $# -eq 2 ] || { sed -n '4,10p' "$0" >&2; exit 2; }
A=$1 B=$2
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }
bad=0
for f in rootfs.squashfs boot-a.img boot-b.img sbom.spdx.json; do
	if [ ! -f "$A/$f" ] || [ ! -f "$B/$f" ]; then
		echo "missing  $f"; bad=1; continue
	fi
	a=$(sha "$A/$f") b=$(sha "$B/$f")
	if [ "$a" = "$b" ]; then echo "same     $f  $a"; else echo "DIFFERS  $f  $a / $b"; bad=1; fi
done
[ $bad = 0 ] && echo "the builds are identical" || echo "the builds differ"
exit $bad
