#!/bin/sh
# Cross-compile skvmd for the board with the pinned Go (container) and
# Buildroot's toolchain + sysroot for cgo (MPP). Needs the Buildroot toolchain
# and rockchip-mpp already built (scripts/build-image.sh does this first).
#   scripts/in-container.sh scripts/build-skvmd.sh [board]
set -eu
cd "$(dirname "$0")/.."
BOARD=${1:-rm1pe}
VARIANT=${SECUREKVM_VARIANT:-${VARIANT:-release}}
BR=$PWD/work/br-$BOARD-$VARIANT
TAGS=
[ "$VARIANT" = dev ] && TAGS=dev   # development-only flags (skvmd/devbuild_on.go)
ARCH=arm64 TRIPLET=aarch64
[ "$BOARD" != rm1 ] || { ARCH=arm; TRIPLET=arm; }
CC_BIN=$(ls "$BR"/host/bin/$TRIPLET-*-gcc 2>/dev/null | head -1)
[ -x "$CC_BIN" ] || { echo "Buildroot toolchain not built yet in $BR" >&2; exit 1; }
SYSROOT=$("$CC_BIN" -print-sysroot)
[ -f "$SYSROOT/usr/include/rockchip/rk_mpi.h" ] || { echo "rockchip-mpp not built yet" >&2; exit 1; }

mkdir -p "out/$BOARD"
cd skvmd
export GOCACHE=/src/work/gocache GOFLAGS=-mod=vendor GOTOOLCHAIN=local
CGO_ENABLED=1 GOOS=linux GOARCH=$ARCH GOARM=7 CC="$CC_BIN" \
    go build -tags "$TAGS" -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "../out/$BOARD/skvmd" .
cd ..
echo "skvmd: $(stat -c%s "out/$BOARD/skvmd") bytes, sha256 $(sha256sum "out/$BOARD/skvmd" | cut -d' ' -f1)"
