#!/bin/sh
# Buildroot post-build hook. $1 = target rootfs directory, $2 = board
# (from BR2_ROOTFS_POST_SCRIPT_ARGS in the board's defconfig).
# Development images (SECUREKVM_VARIANT=dev) take owner-specific inputs from
# the git-ignored ./device directory, and have SSH on by default:
#   device/authorized_keys     SSH public keys allowed to log in as root
#   device/root-password.hash  crypt(3) hash for serial-console login
# Release images contain no keys or passwords: SSH is off and root is locked
# until the owner adds keys and a root password in the web settings.
set -eu
TARGET=$1
BOARD=${2:?post-build: no board (BR2_ROOTFS_POST_SCRIPT_ARGS)}
case "$BOARD" in rm1pe|rm4pe|rmq1) ;; *) echo "post-build: unknown board $BOARD" >&2; exit 1 ;; esac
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

# Extras that packages install but nothing in the image uses: nettle's
# command-line tools, the C++ bindings of gmp and gnutls (only MPP needs
# libstdc++), and libstdc++'s gdb helper.
rm -f "$TARGET"/usr/bin/nettle-hash "$TARGET"/usr/bin/nettle-lfib-stream \
    "$TARGET"/usr/bin/nettle-pbkdf2 "$TARGET"/usr/bin/pkcs1-conv "$TARGET"/usr/bin/sexp-conv \
    "$TARGET"/usr/lib/libgmpxx.so* "$TARGET"/usr/lib/libgnutlsxx.so* "$TARGET"/usr/lib/libstdc++.so*-gdb.py

# The KVM service (cross-compiled by scripts/build-skvmd.sh)
[ -x "$SRC/out/$BOARD/skvmd" ] || { echo "post-build: out/$BOARD/skvmd missing" >&2; exit 1; }
install -m 0755 "$SRC/out/$BOARD/skvmd" "$TARGET/usr/bin/skvmd"

# The serial console's name depends on the processor
[ "$BOARD" != rmq1 ] || sed -i 's/ttyFIQ0/ttyS0/g' "$TARGET/etc/inittab"

# Persistent SSH host keys live on /data
rm -rf "$TARGET/etc/dropbear"
ln -sfn /data/dropbear "$TARGET/etc/dropbear"


# Time zone: set in the web settings (skvmd settings/timezone.go); without
# the link in /data, glibc uses UTC.
rm -f "$TARGET/etc/timezone"
ln -sfn /data/localtime "$TARGET/etc/localtime"
[ -d "$TARGET/usr/share/zoneinfo" ] || { echo "post-build: no zoneinfo (BR2_TARGET_TZ_INFO)" >&2; exit 1; }

# macOS metadata files (AppleDouble "._*", .DS_Store) appear when a tree is
# copied from a Mac with its tar; they would end up in the image.
junk=$(find "$TARGET" \( -name '._*' -o -name .DS_Store \) | head -n 5)
[ -z "$junk" ] || { echo "post-build: macOS metadata files in the image (copy the tree without them):" >&2; echo "$junk" >&2; exit 1; }

# Hostname and DNS are set at run time from the network settings
# (S40network and the udhcpc script write them in /run/net). Both links are
# set here rather than left to Buildroot's skeleton, which moved
# resolv.conf from /tmp to /run in 2026.11.
ln -sf ../run/net/hosts "$TARGET/etc/hosts"
ln -sf ../run/net/resolv.conf "$TARGET/etc/resolv.conf"
rm -f "$TARGET/etc/network/interfaces"

# SSH keys, root password and SSH default. The image's keys are the default;
# the live files are generated in /run at boot (S03accounts) so keys, key
# login and the root password can be changed in the settings.
variant=${SECUREKVM_VARIANT:-release}
install -d -m 0755 "$TARGET/etc/securekvm"
install -d -m 0700 "$TARGET/root/.ssh"
rm -f "$TARGET/root/.ssh/authorized_keys"
ln -s /run/ssh/authorized_keys "$TARGET/root/.ssh/authorized_keys"
if [ "$variant" = release ]; then
    : > "$TARGET/etc/securekvm/authorized_keys.base"
    chmod 0600 "$TARGET/etc/securekvm/authorized_keys.base"
    sed -i 's|^root:[^:]*:|root:*:|' "$TARGET/etc/shadow"
    echo off > "$TARGET/etc/securekvm/ssh.default"
else
    [ -s "$DEV/authorized_keys" ] || { echo "post-build: device/authorized_keys missing" >&2; exit 1; }
    install -m 0600 "$DEV/authorized_keys" "$TARGET/etc/securekvm/authorized_keys.base"
    [ -s "$DEV/root-password.hash" ] || { echo "post-build: device/root-password.hash missing" >&2; exit 1; }
    hash=$(cat "$DEV/root-password.hash")
    sed -i "s|^root:[^:]*:|root:$hash:|" "$TARGET/etc/shadow"
    echo on > "$TARGET/etc/securekvm/ssh.default"
fi
chmod 0644 "$TARGET/etc/securekvm/ssh.default"
grep -q '^root::' "$TARGET/etc/shadow" && { echo "post-build: empty root password" >&2; exit 1; }
if [ "$variant" = release ]; then
    grep -q '^root:\*:' "$TARGET/etc/shadow" || { echo "post-build: release image has a root password" >&2; exit 1; }
    [ ! -s "$TARGET/etc/securekvm/authorized_keys.base" ] || { echo "post-build: release image has SSH keys" >&2; exit 1; }
fi

# Build identification
{
    echo "SECUREKVM_BOARD=$BOARD"
    # git describe, or .version written by whoever synced a tree without .git
    v=$(git -C "$SRC" describe --always --dirty 2>/dev/null || head -n1 "$SRC/.version" 2>/dev/null || echo unknown)
    [ "$variant" = release ] || v="$v-$variant"
    echo "SECUREKVM_VERSION=$v"
    echo "SECUREKVM_VARIANT=$variant"
    # Update bundles with a lower rollback index are refused (keys/README.md)
    r=$(grep -v '^#' "$SRC/keys/rollback-index" | head -n1)
    case "$r" in ''|*[!0-9]*) echo "post-build: keys/rollback-index is not a number" >&2; exit 1 ;; esac
    echo "SECUREKVM_ROLLBACK=$r"
} > "$TARGET/etc/securekvm-release"

# Roots trusted for signed update bundles (public certificates; the keys
# stay offline). Development images also trust device/update-roots/.
rm -rf "$TARGET/etc/securekvm/update-roots" "$TARGET/etc/securekvm/update-revoked"
install -d -m 0755 "$TARGET/etc/securekvm/update-roots"
roots="$SRC/keys/update-roots"
[ "$variant" = release ] || roots="$roots $DEV/update-roots"
for d in $roots; do
    for c in "$d"/*.pem; do
        [ -f "$c" ] || continue
        grep -q 'PRIVATE KEY' "$c" && { echo "post-build: $c contains a private key" >&2; exit 1; }
        install -m 0644 "$c" "$TARGET/etc/securekvm/update-roots/"
    done
done
[ ! -f "$SRC/keys/update-revoked" ] || install -m 0644 "$SRC/keys/update-revoked" "$TARGET/etc/securekvm/update-revoked"
ls "$TARGET/etc/securekvm/update-roots/"*.pem >/dev/null 2>&1 ||
    echo "post-build: WARNING: no update root certificate; this image will refuse every update bundle" >&2

# Component licenses for the About page (scripts/collect-licenses.py; the
# first pass of build-image.sh runs before they are collected)
rm -rf "$TARGET/usr/share/securekvm/legal"
if [ -s "$SRC/out/$BOARD/legal/index.json" ]; then
    install -d -m 0755 "$TARGET/usr/share/securekvm"
    cp -r "$SRC/out/$BOARD/legal" "$TARGET/usr/share/securekvm/legal"
    chmod -R u=rwX,go=rX "$TARGET/usr/share/securekvm/legal"
fi

# Release images carry no diagnostic tools (see configs/dev.fragment)
if [ "${SECUREKVM_VARIANT:-release}" = release ]; then
    for f in usr/bin/v4l2-ctl usr/bin/mpi_enc_test usr/sbin/i2cget bin/devmem sbin/devmem; do
        [ ! -e "$TARGET/$f" ] || { echo "post-build: release image contains $f" >&2; exit 1; }
    done
fi

# Policy: no cloud, relay or tunnel components
"$SRC/scripts/check-forbidden.sh" "$TARGET"
