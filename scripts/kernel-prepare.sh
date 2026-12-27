#!/bin/sh
# Prepare the RM1PE kernel tree in work/kernel:
#   1. rockchip-linux/kernel develop-6.1 at the pinned commit (sources.lock),
#      brought to the latest 6.1 stable release by kernel/stable (README there)
#   2. the RM1PE board device tree (kernel/dts) and defconfig
#      (kernel/rm1pe_defconfig), from GL.iNet's published kernel-6.1
#   3. SecureKVM's own drivers (kernel/drivers, copied to the same paths)
#   4. SecureKVM patches from kernel/patches
# The tree is rebuilt whenever any of these inputs change.
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh

K=work/kernel
DTS_DIR=arch/arm64/boot/dts/rockchip
STAMP=$(cat sources.lock kernel/rm1pe_defconfig $(find kernel/dts kernel/drivers -type f | LC_ALL=C sort) kernel/stable/* kernel/patches/*.patch | sha256sum | cut -d' ' -f1)

if [ "$(cat "$K/.securekvm-prepared" 2>/dev/null)" = "$STAMP" ]; then
    echo "kernel tree already prepared in $K"
    exit 0
fi

rm -rf "$K"
git_fetch_pinned rockchip_kernel "$K"

# Upstream stable fixes, merged onto Rockchip's tree (kernel/stable/README.md)
(cd kernel/stable && sha256sum -c --quiet SHA256SUMS)
for s in kernel/stable/*.patch.xz; do
    echo "applying $(basename "$s")"
    xz -dc "$s" | git -C "$K" apply
done

cp kernel/dts/*.dts kernel/dts/*.dtsi "$K/$DTS_DIR/"
for d in kernel/dts/*.dts; do
    echo "dtb-\$(CONFIG_ARCH_ROCKCHIP) += $(basename "$d" .dts).dtb" >> "$K/$DTS_DIR/Makefile"
done
# The RM1's SoC (RV1126) is 32-bit
cp kernel/dts/arm/*.dts "$K/arch/arm/boot/dts/"
for d in kernel/dts/arm/*.dts; do
    echo "dtb-\$(CONFIG_ARCH_ROCKCHIP) += $(basename "$d" .dts).dtb" >> "$K/arch/arm/boot/dts/Makefile"
done
cp kernel/rm1pe_defconfig "$K/arch/arm64/configs/securekvm_rm1pe_defconfig"
(cd kernel/drivers && find . -type f) | while read -r f; do
    cp "kernel/drivers/$f" "$K/drivers/$f"
done

cd "$K"
for p in ../../kernel/patches/*.patch; do
    [ -e "$p" ] || continue
    echo "applying $(basename "$p")"
    git apply "$p"
done
touch .scmversion          # no '+' in the release string
echo "$STAMP" > .securekvm-prepared
grep -E '^(VERSION|PATCHLEVEL|SUBLEVEL) ' Makefile
