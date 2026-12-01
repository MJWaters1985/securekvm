#!/bin/sh
# Build the securekvm root filesystem with Buildroot (run inside the container).
#   scripts/in-container.sh scripts/build-image.sh [board]
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh
BOARD=${1:-rm1pe}
BR=work/buildroot
O=$PWD/work/br-$BOARD

[ -d "$BR/.git" ] || git_fetch_pinned buildroot "$BR"
make -C "$BR" O="$O" BR2_EXTERNAL="$PWD/br2-external" "securekvm_${BOARD}_defconfig"
# Toolchain, MPP and the audio libraries first, so skvmd can be cross-compiled before the rootfs
# is assembled (post-build installs it).
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}" toolchain rockchip-mpp tinyalsa opus
scripts/build-skvmd.sh "$BOARD"
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}"

# Licenses of everything in the image (shown on the About page): collect
# them from Buildroot's legal-info, the kernel and the Go modules, then let
# the post-build hook install them and rebuild the root filesystem.
make -C "$BR" O="$O" legal-info >/dev/null
KREL=$(cat out/kernel-a/kernelrelease 2>/dev/null || cat out/kernel-b/kernelrelease)
python3 scripts/collect-licenses.py "$O/legal-info" work/kernel "$KREL" "$(go env GOROOT)" "$O/host/opt/ext-toolchain" "out/$BOARD/legal"
make -C "$BR" O="$O" -j"${JOBS:-$(nproc)}"
[ -s "$O/target/usr/share/securekvm/legal/index.json" ] || { echo "license index missing from the image" >&2; exit 1; }

mkdir -p out/$BOARD
cp "$O/images/rootfs.squashfs" out/$BOARD/
size=$(stat -c%s out/$BOARD/rootfs.squashfs)
echo "rootfs.squashfs: $size bytes"
# Phase 1 test layout puts the root on the 32 MiB 'backup' partition.
[ "$size" -le $((32 * 1024 * 1024)) ] || { echo "rootfs too big for the backup partition" >&2; exit 1; }
