#!/bin/sh
# Buildroot post-build hook for the RM1PE. $1 = target rootfs directory.
# Owner-specific inputs come from the git-ignored ./device directory:
#   device/modules/*.ko        vendor encoder modules (scripts/fetch-device-files.sh)
#   device/authorized_keys     SSH public keys allowed to log in as root
#   device/root-password.hash  crypt(3) hash for serial-console login
set -eu
TARGET=$1
SRC=/src
DEV=$SRC/device
KREL=6.1.141

# Persistent SSH host keys live on /data
rm -rf "$TARGET/etc/dropbear"
ln -sfn /data/dropbear "$TARGET/etc/dropbear"

# Vendor encoder modules from the owner's device (never committed or shipped)
mkdir -p "$TARGET/lib/modules/$KREL/extra"
for m in kmpp rockit_osal rockit_base rockit; do
    if [ -f "$DEV/modules/$m.ko" ]; then
        install -m 0644 "$DEV/modules/$m.ko" "$TARGET/lib/modules/$KREL/extra/"
    else
        echo "post-build: WARNING $m.ko not in device/modules; no hardware encoder" >&2
    fi
done

# SSH keys
[ -s "$DEV/authorized_keys" ] || { echo "post-build: device/authorized_keys missing" >&2; exit 1; }
install -d -m 0700 "$TARGET/root/.ssh"
install -m 0600 "$DEV/authorized_keys" "$TARGET/root/.ssh/authorized_keys"

# Serial-console password (never an empty password)
if [ -s "$DEV/root-password.hash" ]; then
    hash=$(cat "$DEV/root-password.hash")
    sed -i "s|^root:[^:]*:|root:$hash:|" "$TARGET/etc/shadow"
else
    echo "post-build: device/root-password.hash missing; refusing to build a root account without a password" >&2
    exit 1
fi
grep -q '^root::' "$TARGET/etc/shadow" && { echo "post-build: empty root password" >&2; exit 1; }

# Build identification
{
    echo "SECUREKVM_BOARD=rm1pe"
    echo "SECUREKVM_VERSION=$(git -C "$SRC" describe --always --dirty 2>/dev/null || echo unknown)"
} > "$TARGET/etc/securekvm-release"

# Policy: no cloud, relay or tunnel components
"$SRC/scripts/check-forbidden.sh" "$TARGET"
