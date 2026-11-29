#!/bin/sh
# Cross-compile skvmd for the board with the pinned Go (container) and
# Buildroot's toolchain + sysroot for cgo (MPP). Needs the Buildroot toolchain
# and rockchip-mpp already built (scripts/build-image.sh does this first).
#   scripts/in-container.sh scripts/build-skvmd.sh [board]
set -eu
cd "$(dirname "$0")/.."
BOARD=${1:-rm1pe}
BR=$PWD/work/br-$BOARD
CC_BIN=$(ls "$BR"/host/bin/aarch64-*-gcc 2>/dev/null | head -1)
[ -x "$CC_BIN" ] || { echo "Buildroot toolchain not built yet in $BR" >&2; exit 1; }
SYSROOT=$("$CC_BIN" -print-sysroot)
[ -f "$SYSROOT/usr/include/rockchip/rk_mpi.h" ] || { echo "rockchip-mpp not built yet" >&2; exit 1; }

mkdir -p "out/$BOARD"
cd skvmd
export GOCACHE=/src/work/gocache GOFLAGS=-mod=vendor GOTOOLCHAIN=local
CGO_ENABLED=1 GOOS=linux GOARCH=arm64 CC="$CC_BIN" \
    go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o "../out/$BOARD/skvmd" .
cd ..
echo "skvmd: $(stat -c%s "out/$BOARD/skvmd") bytes, sha256 $(sha256sum "out/$BOARD/skvmd" | cut -d' ' -f1)"
