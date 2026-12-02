#!/bin/sh
# Run a command inside the SecureKVM build container.
#   scripts/in-container.sh scripts/kernel-prepare.sh
# Uses podman if present, else docker. Work and download caches live in ./work and ./dl.
set -eu
cd "$(dirname "$0")/.."
ENGINE=${ENGINE:-$(command -v podman || command -v docker)}
IMAGE=securekvm-build:latest

if ! "$ENGINE" image exists "$IMAGE" 2>/dev/null && ! "$ENGINE" image inspect "$IMAGE" >/dev/null 2>&1; then
    "$ENGINE" build -t "$IMAGE" -f container/Containerfile container
fi

mkdir -p work dl out
USERNS=""
case "$ENGINE" in *podman) USERNS="--userns=keep-id" ;; esac

exec "$ENGINE" run --rm -i $USERNS \
    -v "$PWD:/src:Z" \
    -e SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || date +%s)}" \
    -e KERNEL_EXTRA="${KERNEL_EXTRA:-}" \
    -e VARIANT="${VARIANT:-}" \
    -e JOBS="${JOBS:-$(nproc)}" \
    "$IMAGE" "$@"
