#!/bin/sh
# Build a SecureKVM image (run inside the container): the root filesystem
# with Buildroot and its dm-verity hash tree, then both slots' kernels and
# boot images, which carry its root hash.
#   [VARIANT=dev] scripts/in-container.sh scripts/build-image.sh [board]
# VARIANT=release (default) is what ships; dev adds diagnostic tools
# (br2-external/configs/dev.fragment) and skvmd's development flags. Each
# variant has its own Buildroot output directory, because Buildroot does not
# remove a package's files from an existing build when it is turned off.
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh
BOARD=${1:-rm1pe}
BR=work/buildroot
VARIANT=${VARIANT:-release}
case "$VARIANT" in release|dev) ;; *) echo "VARIANT must be release or dev" >&2; exit 2 ;; esac
export SECUREKVM_VARIANT=$VARIANT   # read by build-skvmd.sh and post-build.sh
O=$PWD/work/br-$BOARD-$VARIANT

# Buildroot at the pinned commit or tag: fetched again when sources.lock changes, and
# an output directory is only reused with the Buildroot that made it.
br_ref=$(lock_field buildroot 3)
if [ "$(cat "$BR/.securekvm-ref" 2>/dev/null)" != "$br_ref" ]; then
    rm -rf "$BR"
    git_fetch_pinned buildroot "$BR"
    echo "$br_ref" > "$BR/.securekvm-ref"
fi
check_buildroot "$BR"
if [ -d "$O" ] && [ "$(cat "$O/.securekvm-buildroot" 2>/dev/null)" != "$br_ref" ]; then
    echo "Buildroot is now $br_ref: starting $O afresh"
    rm -rf "$O"
fi
mkdir -p "$O"
echo "$br_ref" > "$O/.securekvm-buildroot"
make -C "$BR" O="$O" BR2_EXTERNAL="$PWD/br2-external" "securekvm_${BOARD}_defconfig"
if [ "$VARIANT" = dev ]; then
    cat br2-external/configs/dev.fragment >> "$O/.config"
    make -C "$BR" O="$O" olddefconfig
fi
# Toolchain, MPP and the audio libraries first, so skvmd can be cross-compiled before the rootfs
# is assembled (post-build installs it).
case "$BOARD" in rmq1) ENCODER= ;; *) ENCODER=rockchip-mpp ;; esac # the GL-RMQ1's encoder is a kernel driver
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}" toolchain $ENCODER tinyalsa opus
scripts/build-skvmd.sh "$BOARD"
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}"

# Licenses of everything in the image (shown on the About page): collect
# them from Buildroot's legal-info, the kernel and the Go modules, then let
# the post-build hook install them and rebuild the root filesystem.
make -C "$BR" O="$O" legal-info >/dev/null
# The kernel is built later (its command line carries this root filesystem's
# hash), so take its version from the prepared source tree.
case "$BOARD" in
rmq1) K=work/kernel-rmq1; scripts/kernel-rmq1.sh prepare >/dev/null ;;
*)    K=work/kernel; scripts/kernel-prepare.sh >/dev/null ;;
esac
KREL=$(make -s -C $K kernelversion)
python3 scripts/collect-licenses.py "$O/legal-info" $K "$KREL" "$(go env GOROOT)" "out/$BOARD/legal"
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}"
[ -s "$O/target/usr/share/securekvm/legal/index.json" ] || { echo "license index missing from the image" >&2; exit 1; }

mkdir -p out/$BOARD
rm -f out/$BOARD/verity out/$BOARD/boot-a.img out/$BOARD/boot-b.img out/$BOARD/sbom.spdx.json # nothing stale from another build
cp "$O/images/rootfs.squashfs" out/$BOARD/
sed -n 's/^SECUREKVM_VERSION=//p' "$O/target/etc/securekvm-release" > out/$BOARD/version
cp "$O/target/etc/securekvm-release" out/$BOARD/securekvm-release # board, version, rollback (make-bundle.sh)

# dm-verity: the hash tree goes after the squashfs in the same file (and
# partition), and its root hash into both slots' kernels, so each kernel
# mounts only this root filesystem. Then the boot images for both slots.
python3 scripts/verity.py out/$BOARD/rootfs.squashfs > out/$BOARD/verity.new
mv out/$BOARD/verity.new out/$BOARD/verity
for s in a b; do
    [ "$BOARD" != rmq1 ] || { scripts/kernel-rmq1.sh $s; continue; }
    BOARD=$BOARD SLOT=$s VERITY=out/$BOARD/verity scripts/kernel-build.sh
    SLOT=$s scripts/build-fit.sh "$BOARD"
done
[ "$BOARD" != rmq1 ] || scripts/kernel-rmq1.sh start

size=$(stat -c%s out/$BOARD/rootfs.squashfs)
echo "rootfs.squashfs with its hash tree ($VARIANT): $size bytes, root hash $(sed -n 's/^ROOT_HASH=//p' out/$BOARD/verity)"
# Slot B's root partition ('backup') is the smaller one, 32 MiB (the
# GL-RMQ1's two flash volumes are bigger).
[ "$size" -le $((32 * 1024 * 1024)) ] || { echo "rootfs too big for the backup partition" >&2; exit 1; }

# Software bill of materials: every component with its version and
# license, and the image files with their SHA-256.
python3 scripts/sbom.py out/$BOARD > out/$BOARD/sbom.spdx.json
