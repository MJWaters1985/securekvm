#!/bin/sh
# Prepare the RM1PE kernel tree in work/kernel:
#   1. gl-inet/kernel-6.1 at the pinned commit (6.1.118 base)
#   2. upstream stable incremental patches up to 6.1.141 (must match the vendor
#      encoder modules' vermagic), applied with -F0
#   3. macpit/glkvm-rm1pe-kernel patches 0001-0004 (reject resolution, build fix,
#      missing defconfig options, LT6911C driver with the `version` attribute)
#   4. securekvm patches from kernel/patches
# Every download is checked against a recorded sha256.
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh

K=work/kernel
STABLE_FROM=118
STABLE_TO=141

if [ -e "$K/.securekvm-prepared" ]; then
    echo "kernel tree already prepared in $K (rm -rf it to start over)"
    exit 0
fi

rm -rf "$K"
git_fetch_pinned gl_kernel "$K"
git_fetch_pinned macpit_patches work/macpit

# Upstream stable incrementals, verified against kernel/stable-incr.sha256.
mkdir -p dl/stable
for v in $(seq $((STABLE_FROM + 1)) $STABLE_TO); do
    f="patch-6.1.$((v - 1))-$v.xz"
    [ -f "dl/stable/$f" ] || curl -fsSL -o "dl/stable/$f" "https://cdn.kernel.org/pub/linux/kernel/v6.x/incr/$f"
done
verify_or_record kernel/stable-incr.sha256 dl/stable

cd "$K"
for v in $(seq $((STABLE_FROM + 1)) $STABLE_TO); do
    # Rejects here are expected; macpit 0001 resolves all of them.
    xz -dc "../../dl/stable/patch-6.1.$((v - 1))-$v.xz" | patch -p1 -F0 -s --no-backup-if-mismatch -r - || true
done
for p in ../macpit/patches/000[1-4]-*.patch; do
    echo "applying $(basename "$p")"
    git apply --whitespace=nowarn "$p"
done
for p in ../../kernel/patches/*.patch; do
    [ -e "$p" ] || continue
    echo "applying $(basename "$p")"
    git apply "$p"
done
touch .scmversion          # keep the release string exactly 6.1.141 (no '+')
touch .securekvm-prepared
grep -E '^(VERSION|PATCHLEVEL|SUBLEVEL) ' Makefile
