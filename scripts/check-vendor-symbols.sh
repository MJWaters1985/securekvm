#!/bin/sh
# Verify that every symbol the vendor encoder modules import is exported by our
# kernel. The vendor modules come from the user's own device (device/modules/,
# never committed); see scripts/fetch-device-files.sh.
# Method from macpit/glkvm-rm1pe-kernel docs/build.md.
set -eu
cd "$(dirname "$0")/.."
D=device/modules
SYMVERS=out/kernel/Module.symvers
NM=aarch64-linux-gnu-nm
MODS="kmpp.ko rockit.ko rockit_base.ko rockit_osal.ko"   # kmpp_smart (proprietary) is not used

for m in $MODS; do [ -f "$D/$m" ] || { echo "missing $D/$m" >&2; exit 1; }; done
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for m in $MODS; do $NM --defined-only "$D/$m" | awk '{print $3}'; done | sort -u > "$tmp/exports"
for m in $MODS; do $NM -u "$D/$m" | awk '{print $2}'; done | sort -u > "$tmp/undefined"
awk '{print $2}' "$SYMVERS" | sort -u > "$tmp/kernel"
comm -23 "$tmp/undefined" "$tmp/exports" | comm -23 - "$tmp/kernel" > "$tmp/missing"
if [ -s "$tmp/missing" ]; then
    echo "kernel lacks symbols the vendor modules need:" >&2
    cat "$tmp/missing" >&2
    exit 1
fi
echo "vendor module symbols: all $(wc -l < "$tmp/undefined") resolved"
