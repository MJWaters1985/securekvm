#!/bin/sh
# Phase 1 one-shot test install over USB (device in Rockchip Loader mode).
#
# Writes our kernel FIT to the 'recovery' partition and our root filesystem to
# the empty 'backup' partition. The stock 'boot' and 'rootfs' partitions are
# NOT touched, so a normal boot still starts the stock firmware. To test, boot
# once with reboot reason "recovery" (scripts/test-boot.sh). If that boot fails,
# a power cycle clears the reboot reason and the device boots stock again.
#
#   scripts/usb-test-flash.sh <boot.img> <rootfs.squashfs> <full-emmc-backup.img>
#
# Refuses to run without a full eMMC backup whose .sha256 file verifies.
# Every write is read back and compared.
set -eu
RK=${RKDEVELOPTOOL:-rkdeveloptool}
BOOT=${1:?boot.img}
ROOTFS=${2:?rootfs.squashfs}
BACKUP=${3:?full eMMC backup image}

# Expected GPT layout (sectors) on GL-RM1PE stock firmware.
RECOVERY_LBA=0x18000
BACKUP_LBA=0x28000
PART_SECTORS=$((0x10000))     # 32 MiB each

sha() { shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1 || sha256sum "$1" | cut -d' ' -f1; }
die() { echo "usb-test-flash: $*" >&2; exit 1; }

echo "== checking backup"
[ -f "$BACKUP" ] && [ -f "$BACKUP.sha256" ] || die "need $BACKUP and $BACKUP.sha256"
[ "$(sha "$BACKUP")" = "$(cut -d' ' -f1 < "$BACKUP.sha256")" ] || die "backup checksum does not verify"

echo "== checking device"
"$RK" ld 2>&1 | grep -q 'Loader' || die "no Rockchip device in Loader mode"
ppt=$("$RK" ppt 2>&1)
echo "$ppt" | grep -qE '^0[0-9][[:space:]]+00018000[[:space:]]+recovery$' || die "unexpected partition table (recovery)"
echo "$ppt" | grep -qE '^0[0-9][[:space:]]+00028000[[:space:]]+backup$'   || die "unexpected partition table (backup)"
echo "$ppt" | grep -qE '^0[0-9][[:space:]]+00038000[[:space:]]+rootfs$'   || die "unexpected partition table (rootfs)"

for f in "$BOOT" "$ROOTFS"; do
    s=$(wc -c < "$f" | tr -d ' ')
    [ $((s % 512)) -eq 0 ] || die "$f is not a whole number of sectors"
    [ $((s / 512)) -le $PART_SECTORS ] || die "$f does not fit in 32 MiB"
done

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
write_verify() {  # lba file label
    n=$(( $(wc -c < "$2" | tr -d ' ') / 512 ))
    echo "== writing $3 ($n sectors at $1)"
    "$RK" wl "$1" "$2" >/dev/null 2>&1 || die "write of $3 failed"
    "$RK" rl "$1" "$n" "$W/readback" >/dev/null 2>&1 || die "read-back of $3 failed"
    [ "$(sha "$W/readback")" = "$(sha "$2")" ] || die "$3 read-back does not match"
    echo "   verified $(sha "$2")"
}
write_verify $BACKUP_LBA "$ROOTFS" "rootfs -> backup partition"
write_verify $RECOVERY_LBA "$BOOT" "kernel FIT -> recovery partition"
echo "done. 'rkdeveloptool rd' reboots to stock; then scripts/test-boot.sh boots securekvm once."
