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

mkdir -p out/$BOARD
cp "$O/images/rootfs.squashfs" out/$BOARD/
size=$(stat -c%s out/$BOARD/rootfs.squashfs)
echo "rootfs.squashfs: $size bytes"
# Phase 1 test layout puts the root on the 32 MiB 'backup' partition.
[ "$size" -le $((32 * 1024 * 1024)) ] || { echo "rootfs too big for the backup partition" >&2; exit 1; }
