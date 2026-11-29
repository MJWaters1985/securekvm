#!/bin/sh
# Fail the build if a cloud, relay or tunnel component ends up in the root
# filesystem. Project policy, see docs/ARCHITECTURE.md "Non-goals".
#   scripts/check-forbidden.sh <target-rootfs-dir>
# Called from the Buildroot post-build hook.
set -eu
ROOT=${1:?usage: $0 <target-rootfs-dir>}

# File names (basename match anywhere in the rootfs)
NAMES='tailscale tailscaled netbird zerotier-one zerotier-cli cloudflared ngrok
gl-cloud gl_aw gl-p2p-daemon gl-pion eco rtty mptun goodcloud
check_cloud_status.sh check_rtty_status.sh'

# Strings that must not appear in /etc (configs pointing at cloud services)
PATTERNS='goodcloud|gl-inet\.com|glinet\.com|tailscale|netbird|zerotier|cloudflared|ngrok'

bad=0
for n in $NAMES; do
    hits=$(find "$ROOT" -name "$n" 2>/dev/null || true)
    [ -z "$hits" ] || { echo "forbidden component: $hits" >&2; bad=1; }
done
if [ -d "$ROOT/etc" ] && grep -rIlE -i "$PATTERNS" "$ROOT/etc" >/dev/null 2>&1; then
    echo "forbidden references in /etc:" >&2
    grep -rIlE -i "$PATTERNS" "$ROOT/etc" >&2
    bad=1
fi
[ $bad -eq 0 ] || { echo "check-forbidden: FAILED (no cloud/tunnel components allowed)" >&2; exit 1; }
echo "check-forbidden: ok"
