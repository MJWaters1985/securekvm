#!/bin/sh
# Restore partitions from a full eMMC backup over USB (device in Loader mode).
#   scripts/usb-restore.sh <full-emmc-backup.img> <partition>...
# e.g. scripts/usb-restore.sh backup.img recovery backup
# Partition offsets are read from the device's own GPT; each write is read back
# and compared with the corresponding slice of the backup.
set -eu
RK=${RKDEVELOPTOOL:-rkdeveloptool}
IMG=${1:?full eMMC backup image}
shift
[ $# -gt 0 ] || { echo "name at least one partition" >&2; exit 2; }
sha() { shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1 || sha256sum "$1" | cut -d' ' -f1; }
die() { echo "usb-restore: $*" >&2; exit 1; }

[ -f "$IMG.sha256" ] && [ "$(sha "$IMG")" = "$(cut -d' ' -f1 < "$IMG.sha256")" ] || die "backup checksum does not verify"
"$RK" ld 2>&1 | grep -q 'Loader' || die "no Rockchip device in Loader mode"
ppt=$("$RK" ppt 2>&1)

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
for name in "$@"; do
    # start of this partition and of the next one (end = next start)
    start=$(echo "$ppt" | awk -v n="$name" '$3 == n { print $2 }')
    next=$(echo "$ppt" | awk -v n="$name" 'f { print $2; exit } $3 == n { f = 1 }')
    [ -n "$start" ] && [ -n "$next" ] || die "cannot find '$name' (or it is the last partition)"
    s=$((0x$start)); e=$((0x$next)); n=$((e - s))
    echo "== $name: sectors $s..$((e - 1)) ($n)"
    dd if="$IMG" of="$W/part" bs=512 skip=$s count=$n 2>/dev/null
    "$RK" wl $s "$W/part" >/dev/null 2>&1 || die "write failed"
    "$RK" rl $s $n "$W/readback" >/dev/null 2>&1 || die "read-back failed"
    [ "$(sha "$W/readback")" = "$(sha "$W/part")" ] || die "$name read-back does not match"
    echo "   restored and verified"
done
