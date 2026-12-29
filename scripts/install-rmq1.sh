#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Install SecureKVM on a GL.iNet GL-RMQ1 running the stock firmware, over SSH.
#
#   sh install-rmq1.sh [--yes] root@<kvm-address> <bundle.skvm>
#
# (install-rmq1.sh is in the GL-RMQ1's release folder, and in scripts/ of the
# repository.) What it does:
#   1. Checks the signed files and bundle on this computer (verify-bundle.sh;
#      needs openssl) and the device: model, flash layout, stock version and
#      bootloader, as listed in stock-firmware.txt.
#   2. Copies the bundle to the device's media partition and SecureKVM's start
#      program to its recovery partition, and reads both back.
#   3. Restarts the device. The start program checks the bundle's signature
#      again, then replaces the stock system. Don't unplug the device; if the
#      power fails all the same, the installation starts over by itself.
#
# This erases the stock system, its settings, stored images and Wi-Fi network.
# GL.iNet's bootloader and the device's factory data are never written.
# Afterwards Wi-Fi is set up on the device's own screen. Going back to stock
# needs GL.iNet's USB recovery (docs/RECOVERY.md).
#
# Extra ssh options can be given in INSTALL_SSH_OPTS.
set -eu
die() { echo "install: $*" >&2; [ "${STAGE:-}" != check ] || echo "install: nothing was changed on the device." >&2; exit 1; }
sha() { (sha256sum 2>/dev/null || shasum -a 256) | cut -d' ' -f1; }
STAGE=check YES=0
[ "${1:-}" != --yes ] || { YES=1; shift; }
[ $# -eq 2 ] && [ "${1#-}" = "$1" ] || { sed -n '3,25p' "$0" >&2; exit 2; }
HOST=$1 BUNDLE=$2 D=$(cd "$(dirname "$0")" && pwd)
F=$D; [ -f "$F/start.img" ] || F=$D/../out/rmq1
for f in "$BUNDLE" "$F/start.img" "$F/starter" "$D/verify-bundle.sh" "$D/stock-firmware.txt"; do
	[ -s "$f" ] || die "$f is missing"
done
if [ "$F" = "$D" ]; then # a release folder
	echo "Checking the files in $F:"
	sh "$D/verify-bundle.sh" --folder "$F" || die "the files in $F failed their checks"
	for f in start.img starter; do grep -q "  $f\$" "$F/SHA256SUMS" || die "SHA256SUMS does not name $f"; done
else
	echo "Note: $F/start.img is your own build; nothing vouches for it."
fi
echo "Checking the signed bundle $BUNDLE:"
sh "$D/verify-bundle.sh" "$BUNDLE" rmq1 || die "$BUNDLE failed its checks"

TMP=$(mktemp -d)
S="ssh ${INSTALL_SSH_OPTS:-} -o ControlMaster=auto -o ControlPath=$TMP/ctl -o ControlPersist=900 -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes"
trap '$S -O exit "$HOST" >/dev/null 2>&1 || true; rm -rf "$TMP"' EXIT
trap 'echo >&2; die interrupted' INT TERM HUP

echo "== Checking the device"
# </dev/null: ssh would take the answer to the question below.
info=$($S "$HOST" '
	[ ! -e /etc/securekvm-release ] || echo running=securekvm
	echo "model=$(tr "\0" "\n" < /proc/device-tree/model 2>/dev/null | head -n1)"
	echo "version=$(sed -n "s/^RK_VERSION=//p" /etc/version 2>/dev/null | tr -d "\"")"
	echo "board=$(sed -n "s/.*board_id=\(0x[0-9a-fA-F]*\).*/\1/p" /proc/cmdline)"
	df -k /tmp | awk "NR==2 { print \"room=\" \$4 }"' </dev/null) || die "can't reach $HOST over SSH"
v() { printf '%s\n' "$info" | sed -n "s/^$1=//p" | head -n1; }
[ -z "$(v running)" ] || die "the device already runs SecureKVM: update it from its web page"
case "$(v model)" in *RMQ1*|*rmq1*|*Rmq1*) ;; *) die "this is not a GL-RMQ1 ('$(v model)')" ;; esac
# The bootloader's number for the circuit board. The RMQ1SE (0x7) has another
# processor and other connections.
[ "$(v board)" = 0xb ] || die "this hardware version is not supported (board '$(v board)')"
want=$(sed -n 's/^RMQ1|//p' "$D/stock-firmware.txt" | awk -F'|' -v v="$(v version)" '$1 == v { print $2 }')
[ -n "$want" ] || die "stock version '$(v version)' is not in stock-firmware.txt; bring the device to a version listed there first"
$S "$HOST" 'cat /dev/mtd3ro; :' </dev/null > "$TMP/uboot" || die "can't read the bootloader"
$S "$HOST" 'grep "^mtd3:" /proc/mtd' </dev/null | grep -q ' 00040000 "uboot"$' || die "unexpected flash layout"
n=$(od -An -tu4 -j12 -N4 "$TMP/uboot" | tr -d ' ')
[ "$n" -gt 0 ] && [ "$n" -lt 1048576 ] && [ "$(head -c $((n + 1024)) "$TMP/uboot" | sha)" = "$want" ] ||
	die "the bootloader is not the one of this stock version"
size=$(wc -c < "$BUNDLE" | tr -d ' ')
[ "$(v room)" -gt $((size / 1024 + 20000)) ] || die "not enough room in the device's memory"

if [ $YES = 0 ]; then
	printf 'This erases the stock firmware, its settings and stored images on %s.\nType yes to go on: ' "$HOST"
	read -r a || true; [ "$a" = yes ] || die "stopped"
fi

echo "== Copying"
$S "$HOST" 'rm -rf /tmp/skvm && mkdir -m 700 /tmp/skvm'
for f in "$BUNDLE:bundle" "$F/start.img:start.img" "$F/starter:starter"; do
	from=${f%:*} to=${f##*:}
	$S "$HOST" "cat > /tmp/skvm/$to" < "$from"
	[ "$($S "$HOST" "sha256sum /tmp/skvm/$to" | cut -d' ' -f1)" = "$(sha < "$from")" ] || die "$to was not copied correctly"
done
STAGE=prepare
# The stock firmware offers the media partition to the managed computer. The
# start program takes it out of use, once nothing holds it any more.
$S "$HOST" 'chmod 700 /tmp/skvm/starter
	for u in /sys/kernel/config/usb_gadget/*/UDC; do [ ! -e "$u" ] || echo "" > "$u" 2>/dev/null; done
	for u in /sys/kernel/config/usb_gadget/*/functions/mass_storage.*/lun.*/file; do [ ! -e "$u" ] || echo "" > "$u" 2>/dev/null; done
	/tmp/skvm/starter prepare /tmp/skvm/bundle /tmp/skvm/start.img' ||
	die "preparing the installation failed; the stock firmware is still there. Restart the device before trying again."
echo "== Installing: the device restarts now and is ready in about 3 minutes."
$S "$HOST" 'sync; (sleep 1; reboot -f) >/dev/null 2>&1 &' || true
echo "Set up Wi-Fi on the device's screen, then open https://<its address>/ within 15 minutes to choose a password."
