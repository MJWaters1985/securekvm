#!/bin/sh
# Build a kernel for the GL-RMQ1 (run inside the container):
#   scripts/kernel-rmq1.sh prepare   only the source tree, work/kernel-rmq1
#   scripts/kernel-rmq1.sh a|b       a firmware slot's kernel -> out/rmq1/boot-<slot>.img
#   scripts/kernel-rmq1.sh start     the start program (skvmd/cmd/starter) and
#                                    its kernel -> out/rmq1/start.img
# Unlike the other boards' Rockchip kernel this is Linux from kernel.org with
# the patches, drivers and device trees in kernel/rmq1 (see its README). A
# boot image is a zImage with its device tree appended, which both GL.iNet's
# bootloader and the start program take.
#
# A slot's kernel mounts only the root filesystem it was built for: its
# built-in command line names the slot's flash volume and carries the
# dm-verity root hash (VERITY, written by scripts/verity.py).
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh
WHAT=${1:?usage: kernel-rmq1.sh prepare|a|b|start}
case "$WHAT" in prepare|a|b|start) ;; *) echo "usage: $0 prepare|a|b|start" >&2; exit 2 ;; esac
K=work/kernel-rmq1
R=kernel/rmq1

prepare() {
    stamp=$( (lock_field linux 0; cat $(find $R -type f ! -name README.md | LC_ALL=C sort)) | sha256sum | cut -d' ' -f1)
    [ "$(cat "$K/.securekvm-prepared" 2>/dev/null)" = "$stamp" ] && return
    url=$(lock_field linux 2) sum=$(lock_field linux 3)
    tar=dl/$(basename "$url")
    [ -s "$tar" ] || { curl -fsSL -o "$tar.part" "$url" && mv "$tar.part" "$tar"; }
    echo "$sum  $tar" | sha256sum -c --quiet || { echo "$tar: wrong checksum" >&2; exit 1; }
    rm -rf "$K"
    mkdir -p "$K"
    tar -C "$K" --strip-components=1 -xf "$tar"
    for p in $R/patches/*.patch; do
        echo "applying $(basename "$p")"
        patch -d "$K" -p1 -s --no-backup-if-mismatch -F0 < "$p"
    done
    cp $R/drivers/gsv1127x.c "$K/drivers/media/i2c/"
    cp $R/dts/* "$K/arch/arm/boot/dts/axera/"
    touch "$K/.scmversion"
    echo "$stamp" > "$K/.securekvm-prepared"
}

prepare
[ "$WHAT" = prepare ] && { sed -n 's/^\(VERSION\|PATCHLEVEL\|SUBLEVEL\) = //p' "$K/Makefile" | paste -sd.; exit 0; }

# Reproducible, as in kernel-build.sh
: "${SOURCE_DATE_EPOCH:?SOURCE_DATE_EPOCH not set (run through scripts/in-container.sh)}"
export KBUILD_BUILD_TIMESTAMP="$(date -u -d "@$SOURCE_DATE_EPOCH" '+%Y-%m-%d %H:%M:%S UTC')" KBUILD_BUILD_VERSION=1
export GIT_CEILING_DIRECTORIES="$PWD/work"

CON="console=ttyS0,115200n8"
# clk_ignore_unused: the picture the bootloader leaves on the screen, which
# skvmd draws into, needs clocks that no driver claims.
if [ "$WHAT" = start ]; then
    B=work/kernel-rmq1-start DTB=ax620qp-gl-rmq1-start.dtb OUT=out/rmq1/start.img
    FRAGS="$R/start.config" LIMIT=$((12 * 1024 * 1024 - 1024))
    # stop_on_reboot=0: the watchdog must keep running while the start
    # program hands over, or a slot that hangs would never be noticed.
    # loglevel=6: what the start program says is kept for the next system.
    CMDLINE="$CON clk_ignore_unused panic=5 loglevel=6 watchdog.stop_on_reboot=0 watchdog.open_timeout=30"
    [ -x out/rmq1/starter ] || { echo "out/rmq1/starter missing (scripts/build-skvmd.sh rmq1)" >&2; exit 1; }
    mkdir -p work
    {
        echo "dir /dev 0755 0 0"
        echo "nod /dev/console 0600 0 0 c 5 1"
        for d in /proc /sys /etc /etc/update-roots; do echo "dir $d 0755 0 0"; done
        echo "file /init $PWD/out/rmq1/starter 0755 0 0"
        for c in ${START_ROOTS:-keys/update-roots}/*.pem; do
            grep -q 'PRIVATE KEY' "$c" && { echo "$c contains a private key" >&2; exit 1; }
            echo "file /etc/update-roots/$(basename "$c") $PWD/$c 0644 0 0"
        done
        # The start program's number, for replacing it (keys/README.md)
        n=$(grep -v '^#' keys/start-index | head -n1)
        case "$n" in ''|0*|*[!0-9]*) echo "keys/start-index is not a number" >&2; exit 1 ;; esac
        echo "$n" > out/rmq1/start-index
        echo "file /etc/start-index $PWD/out/rmq1/start-index 0644 0 0"
        [ ! -f keys/update-revoked ] || echo "file /etc/update-roots/revoked $PWD/keys/update-revoked 0644 0 0"
    } > work/kernel-rmq1-start.list
else
    B=work/kernel-rmq1-slot DTB=ax620qp-gl-rmq1.dtb OUT=out/rmq1/boot-$WHAT.img
    FRAGS="$R/config $R/hardening.config" LIMIT=$((12 * 1024 * 1024))
    VERITY=${VERITY:-out/rmq1/verity}
    [ -s "$VERITY" ] || { echo "$VERITY missing: build the root filesystem first (build-image.sh)" >&2; exit 1; }
    DATA_BLOCKS= HASH_START= ROOT_HASH= SALT=
    . "./$VERITY"
    case "$DATA_BLOCKS$HASH_START" in ''|*[!0-9]*) echo "$VERITY: bad block counts" >&2; exit 1 ;; esac
    echo "$ROOT_HASH$SALT" | grep -qxE '[0-9a-f]{128}' || { echo "$VERITY: bad root hash or salt" >&2; exit 1; }
    # The volume numbers are fixed when the device is installed: 0 the start
    # program's notes, 1 and 2 the slots' kernels, 3 and 4 their root
    # filesystems, 5 /data.
    case "$WHAT" in a) ROOTDEV=/dev/ubiblock0_3 ;; b) ROOTDEV=/dev/ubiblock0_4 ;; esac
    TABLE="vroot,,,ro,0 $((DATA_BLOCKS * 8)) verity 1 $ROOTDEV $ROOTDEV 4096 4096 $DATA_BLOCKS $HASH_START sha256 $ROOT_HASH $SALT 1 restart_on_corruption"
    # One network block device, and never a look for partitions on it: what
    # it holds is an image somebody else made.
    # The start program's watchdog runs on; a slot that starts no program
    # within open_timeout is given up.
    CMDLINE="$CON clk_ignore_unused nosmp panic=10 watchdog.open_timeout=60 ubi.mtd=skvm,4096 ubi.block=0,skvm_root_$WHAT nbd.nbds_max=1 nbd.max_part=0 dm-mod.create=\\\"$TABLE\\\" dm-mod.waitfor=$ROOTDEV root=/dev/dm-0 skvm.slot=$WHAT rootfstype=squashfs ro rootwait"
fi
SET=work/kernel-rmq1-$WHAT.config
{
    printf 'CONFIG_CMDLINE="%s"\n' "$CMDLINE"
    [ "$WHAT" = start ] && printf 'CONFIG_INITRAMFS_SOURCE="%s"\n' "$PWD/work/kernel-rmq1-start.list"
    true
} > "$SET"

M="make -s -C $K O=$PWD/$B ARCH=arm CROSS_COMPILE=arm-linux-gnueabihf- KBUILD_BUILD_USER=securekvm KBUILD_BUILD_HOST=securekvm"
if ! cmp -s "$K/.securekvm-prepared" "$B/.securekvm-prepared"; then
    rm -rf "$B"
    mkdir -p "$B"
    cp "$K/.securekvm-prepared" "$B/"
fi
cat $FRAGS "$SET" ${KERNEL_EXTRA:-} > "$B/wanted.config"
cp "$B/wanted.config" "$B/.config"
$M olddefconfig

# Fail if an option did not stick (see kernel-build.sh)
grep -E "^(CONFIG_[A-Z0-9_]+=.*|# CONFIG_[A-Z0-9_]+ is not set)$" "$B/wanted.config" | while read -r line; do
    case "$line" in
        "# CONFIG_"*) opt=${line#\# }; opt=${opt%% *}; if grep -q "^$opt=" "$B/.config"; then echo "$line"; fi ;;
        *)            grep -qxF -- "$line" "$B/.config" || echo "$line" ;;
    esac
done > "$B/not-applied"
[ ! -s "$B/not-applied" ] || { echo "kernel options not applied:" >&2; cat "$B/not-applied" >&2; exit 1; }

rm -f "$B"/usr/initramfs_data.cpio*
$M -j"${JOBS:-$(nproc)}" zImage "axera/$DTB"
mkdir -p out/rmq1
cat "$B/arch/arm/boot/zImage" "$B/arch/arm/boot/dts/axera/$DTB" > "$OUT.new"
size=$(stat -c%s "$OUT.new")
[ "$size" -le "$LIMIT" ] || { echo "$OUT: $size bytes, more than $LIMIT" >&2; exit 1; }
# One mark, which starting it from memory changes (skvmd/cmd/starter/replace.go)
[ "$WHAT" != start ] || [ "$(grep -aoF 'skvm-start-from:flash.' "$OUT.new" | wc -l)" = 1 ] ||
    { echo "$OUT: the start-from mark is not there once" >&2; exit 1; }
mv "$OUT.new" "$OUT"
$M kernelrelease > out/rmq1/kernelrelease
echo "$OUT: Linux $(cat out/rmq1/kernelrelease), $size bytes, sha256 $(sha256sum "$OUT" | cut -d' ' -f1)"
