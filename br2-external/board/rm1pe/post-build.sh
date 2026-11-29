#!/bin/sh
# Buildroot post-build hook for the RM1PE. $1 = target rootfs directory.
# Owner-specific inputs come from the git-ignored ./device directory:
#   device/authorized_keys     SSH public keys allowed to log in as root
#   device/root-password.hash  crypt(3) hash for serial-console login
set -eu
TARGET=$1
SRC=/src
DEV=$SRC/device

# No loadable kernel modules: every driver is built in. Remove any left over
# from earlier builds (Buildroot reuses the target directory) and refuse .ko files.
rm -rf "$TARGET/lib/modules"
if find "$TARGET" -name "*.ko" -o -name "*.ko.*" | grep -q .; then
    echo "post-build: kernel module files found in rootfs:" >&2
    find "$TARGET" -name "*.ko" -o -name "*.ko.*" >&2
    exit 1
fi

# The KVM service (cross-compiled by scripts/build-skvmd.sh)
[ -x "$SRC/out/rm1pe/skvmd" ] || { echo "post-build: out/rm1pe/skvmd missing" >&2; exit 1; }
install -m 0755 "$SRC/out/rm1pe/skvmd" "$TARGET/usr/bin/skvmd"

# Persistent SSH host keys live on /data
rm -rf "$TARGET/etc/dropbear"
ln -sfn /data/dropbear "$TARGET/etc/dropbear"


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
