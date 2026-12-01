#!/bin/sh
# Build the RM1PE kernel from work/kernel (see kernel-prepare.sh) into
# out/kernel-<slot>. SLOT=a: installed system (root on 'rootfs'); SLOT=b
# (default): test slot (root on 'backup'). They differ only in the root= on
# the built-in command line.
set -eu
cd "$(dirname "$0")/.."

K=work/kernel
B=work/kernel-build
SLOT=${SLOT:-b}
case "$SLOT" in a|b) ;; *) echo "SLOT must be a or b" >&2; exit 2 ;; esac
O=out/kernel-$SLOT
SLOTCFG=kernel/slot-$SLOT.config
DEFCONFIG=rv1126bp_gl_rm1_poe_defconfig
DTB=rockchip/rv1126bp-evb-v14.dtb
MAKE="make -C $K O=$PWD/$B ARCH=arm64 CROSS_COMPILE=aarch64-linux-gnu- KBUILD_BUILD_USER=securekvm KBUILD_BUILD_HOST=securekvm"

[ -e "$K/.securekvm-prepared" ] || { echo "run scripts/kernel-prepare.sh first" >&2; exit 1; }

$MAKE $DEFCONFIG
"$K/scripts/kconfig/merge_config.sh" -m -O "$B" "$B/.config" kernel/hardening.config kernel/rm1pe.config "$SLOTCFG" ${KERNEL_EXTRA:-}
$MAKE olddefconfig

# Fail if a hardening option did not stick (e.g. a dependency is missing).
# "=value" lines must appear exactly; "is not set" lines are satisfied when the
# option is absent too (its dependencies are off, so it cannot be enabled).
: > "$B/hardening-missing"
cat kernel/hardening.config kernel/rm1pe.config "$SLOTCFG" ${KERNEL_EXTRA:-} | grep -E "^(CONFIG_[A-Z0-9_]+=.*|# CONFIG_[A-Z0-9_]+ is not set)$" | while read -r line; do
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

$MAKE -j"${JOBS:-$(nproc)}" Image "$DTB"

mkdir -p "$O"
cp "$B/arch/arm64/boot/Image" "$B/arch/arm64/boot/dts/$DTB" "$B/.config" "$O/"
$MAKE -s kernelrelease > "$O/kernelrelease"
echo "kernel $(cat "$O/kernelrelease") (slot $SLOT) -> $O"
