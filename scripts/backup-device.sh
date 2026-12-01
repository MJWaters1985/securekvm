#!/bin/sh
# Save the stock boot partition (and the small partitions SecureKVM may write)
# from the owner's device into ./device, verified by sha256 on both ends.
#   scripts/backup-device.sh root@<kvm-host>
set -eu
cd "$(dirname "$0")/.."
[ $# -eq 1 ] || { echo "usage: $0 root@<kvm-host>" >&2; exit 2; }
SSH="ssh -o BatchMode=yes -o ForwardAgent=no $1"
mkdir -p device
for p in boot backup; do
    remote=$($SSH "sha256sum /dev/block/by-name/$p" | cut -d' ' -f1)
    $SSH "cat /dev/block/by-name/$p" > "device/$p-stock.img"
    local_sum=$(sha256sum "device/$p-stock.img" 2>/dev/null || shasum -a 256 "device/$p-stock.img")
    local_sum=${local_sum%% *}
    [ "$remote" = "$local_sum" ] || { echo "$p: checksum mismatch" >&2; exit 1; }
    echo "$p: saved, sha256 $remote"
done
