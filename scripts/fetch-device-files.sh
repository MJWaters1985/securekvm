#!/bin/sh
# Copy the files we may not redistribute from the user's own device into
# ./device (git-ignored): vendor encoder modules, device tree, resource blob.
#   scripts/fetch-device-files.sh root@<kvm-host>
# Runs on the build host (not in the container). Read-only on the device.
set -eu
cd "$(dirname "$0")/.."
[ $# -eq 1 ] || { echo "usage: $0 root@<kvm-host>" >&2; exit 2; }
SSH="ssh -o BatchMode=yes -o ForwardAgent=no $1"

model=$($SSH 'sed -n "s/^RK_MODEL=//p" /etc/version')
release=$($SSH 'uname -r')
case "$model" in RM1PE) ;; *) echo "unsupported model: $model" >&2; exit 1 ;; esac
[ "$release" = 6.1.141 ] || { echo "unsupported kernel on device: $release" >&2; exit 1; }

mkdir -p device/modules
for m in kmpp rockit rockit_base rockit_osal; do
    $SSH "cat /usr/lib/module/$m.ko" > "device/modules/$m.ko"
done
$SSH 'cat /sys/firmware/fdt' > device/board.dtb
(cd device && sha256sum modules/*.ko board.dtb) > device/SHA256SUMS
echo "fetched from $model into ./device"
cat device/SHA256SUMS
