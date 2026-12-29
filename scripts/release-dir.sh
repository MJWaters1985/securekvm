#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Gather a built image into a folder the installer takes:
#   scripts/release-dir.sh [board]   -> out/release/<board>-<version>/
# Needs out/<board>/boot-a.img, boot-b.img, rootfs.squashfs and verity from
# the same build (build-image.sh).
# securekvm-release names the board (the installer checks it). The folder
# also carries install.sh (with stock-firmware.txt), uninstall.sh, rkfw-list.py
# and squashfs-cat.py, verify-bundle.sh with the update root certificates
# (update-roots/, and update-revoked if there is one) so install.sh can check
# a signed bundle, the software bill of materials (sbom.spdx.json) and a
# SHA256SUMS over everything. Signed update bundles for installed devices come from
# scripts/make-bundle.sh, which also signs the GL-RMQ1's SHA256SUMS.
set -eu
cd "$(dirname "$0")/.."
BOARD=${1:-rm1pe}
O=out/$BOARD
for f in boot-a.img boot-b.img rootfs.squashfs version securekvm-release sbom.spdx.json; do
	[ -s "$O/$f" ] || { echo "release-dir: $O/$f missing" >&2; exit 1; }
done
scripts/check-image.sh "$O"
# Named after the version the images were built as, not the checkout now.
v=$(head -n1 "$O/version")
R=out/release/$BOARD-$v
rm -rf "$R"
mkdir -p "$R"
cp "$O/boot-a.img" "$O/boot-b.img" "$O/rootfs.squashfs" "$O/version" "$O/securekvm-release" "$O/sbom.spdx.json" "$R/"
cp scripts/install.sh scripts/stock-firmware.txt scripts/uninstall.sh scripts/rkfw-list.py scripts/squashfs-cat.py scripts/verify-bundle.sh "$R/"
chmod 755 "$R/install.sh" "$R/uninstall.sh" "$R/rkfw-list.py" "$R/squashfs-cat.py" "$R/verify-bundle.sh"
if [ "$BOARD" = rmq1 ]; then # its own installer, which takes the signed bundle
	rm "$R/install.sh" "$R/uninstall.sh" "$R/rkfw-list.py" "$R/squashfs-cat.py" "$R/boot-a.img" "$R/boot-b.img" "$R/rootfs.squashfs"
	cp "$O/start.img" "$O/starter" scripts/install-rmq1.sh scripts/rmq1-stock-axp.py "$R/"
	chmod 755 "$R/install-rmq1.sh" "$R/starter" "$R/rmq1-stock-axp.py"
fi
mkdir "$R/update-roots"
cp keys/update-roots/*.pem "$R/update-roots/"
[ ! -f keys/update-revoked ] || cp keys/update-revoked "$R/"
(cd "$R" && for f in * update-roots/*; do
	[ -f "$f" ] || continue
	printf '%s  %s\n' "$( (sha256sum "$f" 2>/dev/null || shasum -a 256 "$f") | cut -d' ' -f1)" "$f"
done) > "$R.sums"
mv "$R.sums" "$R/SHA256SUMS"
echo "$R"
