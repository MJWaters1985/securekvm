#!/bin/sh
# Run a command inside the SecureKVM build container.
#   scripts/in-container.sh scripts/kernel-prepare.sh
# Uses podman if present, else docker. Work and download caches live in ./work and ./dl.
set -eu
cd "$(dirname "$0")/.."
ENGINE=${ENGINE:-$(command -v podman || command -v docker)}
mkdir -p work dl out
# The kernel source has files whose names differ only in case, so the tree
# must be on a case-sensitive filesystem (not a default macOS volume).
rm -f work/.case-check work/.CASE-CHECK
touch work/.case-check
if [ -e work/.CASE-CHECK ]; then
    rm -f work/.case-check
    echo "in-container: $PWD is on a case-insensitive filesystem; build from a case-sensitive one (on a Mac: a case-sensitive APFS volume, or a Docker volume)" >&2
    exit 1
fi
rm -f work/.case-check
# Tagged by the Containerfile's hash, so a changed Containerfile builds a new image.
TAG=$( (sha256sum container/Containerfile 2>/dev/null || shasum -a 256 container/Containerfile) | cut -c1-12)
IMAGE=securekvm-build:$TAG

if ! "$ENGINE" image exists "$IMAGE" 2>/dev/null && ! "$ENGINE" image inspect "$IMAGE" >/dev/null 2>&1; then
    "$ENGINE" build -t "$IMAGE" -f container/Containerfile container
fi

# Every timestamp in the image comes from SOURCE_DATE_EPOCH, so the same
# source gives the same image: the last commit's time, or for a copy
# without .git, the SOURCE_DATE_EPOCH passed in (or .source-date-epoch).
EPOCH=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || cat .source-date-epoch 2>/dev/null || true)}
if [ -z "$EPOCH" ]; then
    EPOCH=$(date +%s)
    echo "in-container: no SOURCE_DATE_EPOCH (no git, no .source-date-epoch): this build is not reproducible" >&2
fi
USERNS=""
case "$ENGINE" in *podman) USERNS="--userns=keep-id" ;; esac

# A fixed open-files limit: some engines pass "infinity" (about 2^30), and
# tools that size a table by it fail (glibc's build then loops on a gawk
# "cannot allocate" error). The limit doesn't change what is built.
exec "$ENGINE" run --rm -i $USERNS \
    --ulimit nofile=65536:65536 \
    -v "$PWD:/src:Z" \
    -e SOURCE_DATE_EPOCH="$EPOCH" \
    -e KERNEL_EXTRA="${KERNEL_EXTRA:-}" \
    -e BOARD="${BOARD:-}" -e SLOT="${SLOT:-}" -e VERITY="${VERITY:-}" \
    -e VARIANT="${VARIANT:-}" -e ALLOW_DIRTY="${ALLOW_DIRTY:-}" \
    -e JOBS="${JOBS:-$(nproc)}" \
    "$IMAGE" "$@"
