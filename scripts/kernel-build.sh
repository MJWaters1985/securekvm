#!/bin/sh
# Build the kernel for BOARD (default rm1pe) from work/kernel (see
# kernel-prepare.sh) into out/kernel-<slot> (RM1PE) or
# out/kernel-<board>-<slot>. SLOT=a: installed system (root on 'rootfs'); SLOT=b
# (default): test slot (root on 'backup'). They differ only in the built-in
# command line, which names the root partition and carries the dm-verity
# root hash of the root filesystem it was built for (VERITY, written by
# scripts/verity.py from build-image.sh), so a kernel only mounts that exact
# root filesystem.
set -eu
cd "$(dirname "$0")/.."

K=work/kernel
BOARD=${BOARD:-rm1pe}
SLOT=${SLOT:-b}
VERITY=${VERITY:-out/$BOARD/verity}
# The RM1PE and RM4PE share the SoC, the defconfig and the hardening; a board
# adds its fragment (kernel/<board>.config) and device tree. The RM1 has the
# 32-bit RV1126, with Rockchip's own defconfig.
KARCH=arm64 CROSS=aarch64-linux-gnu- IMAGE=Image UART=0x20810000
DEFCONFIG=securekvm_rm1pe_defconfig
case "$BOARD" in
    rm1pe) B=work/kernel-build; SUFFIX=; FRAGS="kernel/hardening.config kernel/hardening-arm64.config kernel/rm1pe.config"
           DTB=rockchip/rv1126bp-gl-rm1-poe.dtb ;;
    rm4pe) B=work/kernel-build-rm4pe; SUFFIX=-rm4pe
           FRAGS="kernel/hardening.config kernel/hardening-arm64.config kernel/rm1pe.config kernel/rm4pe.config"
           DTB=rockchip/rv1126bp-gl-rm4-poe.dtb ;;
    rm1) B=work/kernel-build-rm1; SUFFIX=-rm1
         KARCH=arm CROSS=arm-linux-gnueabihf- IMAGE=zImage UART=0xff570000
         DEFCONFIG=rv1126_defconfig
         FRAGS="kernel/hardening.config kernel/rm1.config"
         DTB=rv1126-gl-rm1.dtb ;;
    *) echo "unknown BOARD $BOARD" >&2; exit 2 ;;
esac
case "$SLOT" in
    a) ROOTDEV=/dev/mmcblk0p6 # 'rootfs'
       # Corruption in the installed slot restarts into slot B once (the
       # Rockchip "recovery" reboot mode; kernel/patches/0003).
       ONFAIL="dm_verity.restart_cmd=recovery" ;;
    b) ROOTDEV=/dev/mmcblk0p5 # 'backup'
       ONFAIL= ;;             # a normal restart, which starts slot A
    *) echo "SLOT must be a or b" >&2; exit 2 ;;
esac
O=out/kernel$SUFFIX-$SLOT
[ -s "$VERITY" ] || { echo "$VERITY missing: build the root filesystem first (build-image.sh)" >&2; exit 1; }
DATA_BLOCKS= HASH_START= ROOT_HASH= SALT=
. "./$VERITY"
case "$DATA_BLOCKS$HASH_START" in ''|*[!0-9]*) echo "$VERITY: bad block counts" >&2; exit 1 ;; esac
echo "$ROOT_HASH$SALT" | grep -qxE '[0-9a-f]{128}' || { echo "$VERITY: bad root hash or salt" >&2; exit 1; }

# The root filesystem is mapped through dm-verity before it is mounted
# (dm-mod.create, no initramfs): every 4 KiB block is checked against the
# hash tree after the data on the same partition, and a block that doesn't
# match restarts the device (restart_on_corruption). skvm.root names the
# partition for scripts and skvm-update, as root= is the mapped device.
TABLE="vroot,,,ro,0 $((DATA_BLOCKS * 8)) verity 1 $ROOTDEV $ROOTDEV 4096 4096 $DATA_BLOCKS $HASH_START sha256 $ROOT_HASH $SALT 1 restart_on_corruption"
CMDLINE="console=ttyFIQ0 earlycon=uart8250,mmio32,$UART dm-mod.create=\\\"$TABLE\\\" dm-mod.waitfor=$ROOTDEV root=/dev/dm-0 skvm.root=$ROOTDEV rootfstype=squashfs ro rootwait${ONFAIL:+ $ONFAIL} coherent_pool=32K panic=10"
mkdir -p work
SLOTCFG=work/kernel$SUFFIX-slot-$SLOT.config # outside $B, which may be started over below
printf 'CONFIG_CMDLINE="%s"\n' "$CMDLINE" > "$SLOTCFG"
# Reproducible: the version string's build time comes from SOURCE_DATE_EPOCH
# and its build number is fixed (Kbuild counts builds in the build directory).
: "${SOURCE_DATE_EPOCH:?SOURCE_DATE_EPOCH not set (run through scripts/in-container.sh)}"
export KBUILD_BUILD_TIMESTAMP="$(date -u -d "@$SOURCE_DATE_EPOCH" '+%Y-%m-%d %H:%M:%S UTC')"
export KBUILD_BUILD_VERSION=1
# The kernel tree isn't a git repository, but it sits inside this one when
# built from a clone: stop git from finding that, so build steps that ask
# git (Rockchip's MPP driver puts `git log` output in its version string)
# give the same result in a clone, a copy without .git and the source
# archive.
export GIT_CEILING_DIRECTORIES="$PWD/work"
MAKE="make -C $K O=$PWD/$B ARCH=$KARCH CROSS_COMPILE=$CROSS KBUILD_BUILD_USER=securekvm KBUILD_BUILD_HOST=securekvm"

scripts/kernel-prepare.sh   # no-op when the tree is current
# Start the build directory over when the source tree was re-prepared.
if ! cmp -s "$K/.securekvm-prepared" "$B/.securekvm-prepared"; then
    rm -rf "$B"
    mkdir -p "$B"
    cp "$K/.securekvm-prepared" "$B/"
fi

$MAKE $DEFCONFIG
"$K/scripts/kconfig/merge_config.sh" -m -O "$B" "$B/.config" $FRAGS "$SLOTCFG" ${KERNEL_EXTRA:-}
$MAKE olddefconfig

# Fail if a hardening option did not stick (e.g. a dependency is missing).
# "=value" lines must appear exactly; "is not set" lines are satisfied when the
# option is absent too (its dependencies are off, so it cannot be enabled).
: > "$B/hardening-missing"
cat $FRAGS "$SLOTCFG" ${KERNEL_EXTRA:-} | grep -E "^(CONFIG_[A-Z0-9_]+=.*|# CONFIG_[A-Z0-9_]+ is not set)$" | while read -r line; do
    case "$line" in
        "# CONFIG_"*) opt=${line#\# }; opt=${opt%% *}
                      grep -q "^$opt=" "$B/.config" && echo "$line" >> "$B/hardening-missing" ;;
        *)            grep -qxF "$line" "$B/.config" || echo "$line" >> "$B/hardening-missing" ;;
    esac
done
if [ -s "$B/hardening-missing" ]; then
    echo "hardening options not applied:" >&2
    cat "$B/hardening-missing" >&2
    exit 1
fi

# Kbuild doesn't notice a new KBUILD_BUILD_TIMESTAMP for the built-in
# initramfs, whose entries carry it: make it again every time.
rm -f "$B"/usr/initramfs_data.cpio*
$MAKE -j"${JOBS:-$(nproc)}" "$IMAGE" "$DTB"

mkdir -p "$O"
cp "$B/arch/$KARCH/boot/$IMAGE" "$B/.config" "$O/"
cp "$B/arch/$KARCH/boot/dts/$DTB" "$O/board.dtb"
$MAKE -s kernelrelease > "$O/kernelrelease"
echo "kernel $(cat "$O/kernelrelease") ($BOARD, slot $SLOT) -> $O"
