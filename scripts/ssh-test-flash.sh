#!/bin/sh
# Phase 1 one-shot test install over SSH, from the running stock firmware.
# For a device still on stock only; once securekvm is installed, use
# scripts/slot.sh (install-b / test-b / install-a).
#
# Writes our kernel FIT to 'recovery' and our root filesystem to the empty
# 'backup' partition. Stock 'boot' and 'rootfs' are not touched, so normal boots
# keep starting the stock firmware; scripts/test-boot.sh then boots securekvm
# exactly once. Checksums are verified on the device before and after writing.
#
#   scripts/ssh-test-flash.sh root@<kvm-host> <boot-b.img> <rootfs.squashfs>
#
# Undo: scripts/ssh-test-flash.sh --restore root@<kvm-host> <stock recovery.img>
# (GL's official recovery.img for the installed firmware version; 'backup' is
# zeroed again).
#
# Rockchip USB loader-mode reads proved unreliable on these boards (they
# return 0xCC for some ranges depending on transfer size), so all writes and
# verification are done from Linux instead.
set -eu
die() { echo "ssh-test-flash: $*" >&2; exit 1; }
sha() { shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1 || sha256sum "$1" | cut -d' ' -f1; }
PART_BYTES=$((32 * 1024 * 1024))

RESTORE=0
[ "${1:-}" = "--restore" ] && { RESTORE=1; shift; }
HOST=${1:?root@<kvm-host>}
SSH="ssh -o BatchMode=yes -o ForwardAgent=no $HOST"

# Device must be a stock RM1PE we recognise.
info=$($SSH 'sed -n "s/^RK_MODEL=//p;s/^RK_VERSION=//p" /etc/version; uname -r')
echo "$info" | grep -qx RM1PE || die "not an RM1PE: $info"
echo "$info" | grep -qx 6.1.141 || die "unexpected running kernel"

remote_sha() { $SSH "head -c $2 /dev/block/by-name/$1 | sha256sum | cut -d' ' -f1"; }
put() {  # local-file partition label
    f=$1; part=$2
    n=$(wc -c < "$f" | tr -d ' ')
    [ "$n" -le $PART_BYTES ] || die "$f is larger than 32 MiB"
    want=$(sha "$f")
    echo "== $part <- $(basename "$f") ($n bytes)"
    $SSH "cat > /tmp/skvm-$part.img" < "$f"
    [ "$($SSH "sha256sum /tmp/skvm-$part.img | cut -d' ' -f1")" = "$want" ] || die "upload of $f corrupted"
    $SSH "dd if=/tmp/skvm-$part.img of=/dev/block/by-name/$part bs=1M conv=fsync 2>/dev/null && sync && rm -f /tmp/skvm-$part.img"
    $SSH "echo 3 > /proc/sys/vm/drop_caches"
    [ "$(remote_sha "$part" "$n")" = "$want" ] || die "$part read-back does not match"
    echo "   verified $want"
}

if [ $RESTORE -eq 1 ]; then
    REC=${2:?stock recovery.img}
    put "$REC" recovery
    echo "== zeroing backup partition"
    $SSH "dd if=/dev/zero of=/dev/block/by-name/backup bs=1M count=32 conv=fsync 2>/dev/null && sync"
    $SSH "echo 3 > /proc/sys/vm/drop_caches"
    zeros=$(head -c $PART_BYTES /dev/zero | shasum -a 256 | cut -d' ' -f1)
    [ "$(remote_sha backup $PART_BYTES)" = "$zeros" ] || die "backup partition not zero"
    echo "restored."
    exit 0
fi

BOOT=${2:?boot.img}
ROOTFS=${3:?rootfs.squashfs}
# Never overwrite anything but stock content: recovery must be GL's recovery
# image (any version is fine, it is restorable from GL's package) and backup
# must be empty or a previous securekvm test rootfs (squashfs magic 'hsqs').
[ "$($SSH 'head -c 4 /dev/block/by-name/recovery | od -An -tx1 | tr -d " "')" = d00dfeed ] || die "recovery partition does not hold a FIT image"
bk=$($SSH 'head -c 4 /dev/block/by-name/backup | od -An -tx1 | tr -d " "')
case "$bk" in 00000000|68737173) ;; *) die "backup partition holds unknown data ($bk)" ;; esac

put "$ROOTFS" backup
put "$BOOT" recovery
echo "done. scripts/test-boot.sh $HOST boots securekvm once; a power cycle returns to stock."
