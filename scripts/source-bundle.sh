#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# The complete corresponding source of a release, for publishing beside its
# images (GPL-2.0 section 3, GPL-3.0/LGPL-3.0 section 6):
#
#   scripts/in-container.sh scripts/source-bundle.sh [board...]   (default: rm1pe rm4pe rmq1)
#     -> out/release/securekvm-<version>-source.tar
#
# Run it after build-image.sh for every board in the release, from the same
# tree. The archive holds:
#   securekvm-<version>.tar.xz   this repository (kernel config, device trees,
#                                drivers and patches, the stable merge, the
#                                Buildroot external tree, skvmd and its
#                                vendored Go modules, the build scripts)
#   buildroot-<ref>.tar.xz       Buildroot at the pinned commit (legal-info
#                                doesn't save it)
#   linux-rockchip-<commit>.tar.xz  the pinned rockchip-linux/kernel commit
#                                (GL-RM1PE, GL-RM4PE)
#   linux-<version>.tar.xz       kernel.org's archive, as pinned (GL-RMQ1)
#   legal-info/sources/          every target package's source and patches
#                                (from Buildroot's legal-info, all boards)
#   legal-info/<board>/          each board's manifest.csv and buildroot.config
#   SOURCE.md                    how to rebuild and install it
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh
BOARDS=${*:-rm1pe rm4pe rmq1}
VARIANT=${VARIANT:-release}
# Same sources, in the same order, as the images: git first, then the files
# written into a tree without .git (post-build.sh, in-container.sh). A stale
# file left in a checkout must not give the archive a different version or
# time than the images it is published with.
V=$(git describe --always --dirty 2>/dev/null || head -n1 .version 2>/dev/null || true)
EPOCH=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || cat .source-date-epoch 2>/dev/null || true)}
[ -n "$V" ] && [ -n "$EPOCH" ] || { echo "source-bundle: no version or time: run it in a git checkout, or write .version and .source-date-epoch" >&2; exit 1; }
case "$V" in *-dirty) [ "${ALLOW_DIRTY:-}" = 1 ] || { echo "source-bundle: $V is a dirty tree (ALLOW_DIRTY=1 for a test)" >&2; exit 1; } ;; esac

S=work/source-bundle
rm -rf "$S"
mkdir -p "$S/legal-info/sources" out/release
TAR="tar --sort=name --mtime=@$EPOCH --owner=0 --group=0 --numeric-owner"

# This repository. Only tracked paths: never device/ (owner material),
# out/, work/ or dl/. Plus .version and .source-date-epoch, which a build
# without .git reads (in-container.sh, build-image.sh): with them a build of
# the archive gets the same version and timestamps as the release.
if [ -d .git ]; then
    git archive --format=tar --prefix="securekvm-$V/" HEAD > "$S/repo.tar"
else
    $TAR --transform "s|^|securekvm-$V/|" --exclude .DS_Store -cf "$S/repo.tar" \
        .github .gitignore LICENSE README.md SECURITY.md br2-external container docs kernel keys \
        licenses scripts skvmd sources.lock
fi
mkdir -p "$S/meta/securekvm-$V"
echo "$V" > "$S/meta/securekvm-$V/.version"
echo "$EPOCH" > "$S/meta/securekvm-$V/.source-date-epoch"
$TAR -rf "$S/repo.tar" -C "$S/meta" "securekvm-$V/.version" "securekvm-$V/.source-date-epoch"
xz -9 -T1 < "$S/repo.tar" > "$S/securekvm-$V.tar.xz"
rm -rf "$S/repo.tar" "$S/meta"

# Pinned Buildroot and kernel, exactly as fetched (before any patches).
br=$(lock_field buildroot 3)
check_buildroot work/buildroot
git -C work/buildroot archive --prefix="buildroot-$br/" HEAD | xz -9 -T1 > "$S/buildroot-$br.tar.xz"
KERNELS=
case " $BOARDS " in *" rm1pe "*|*" rm4pe "*)
    kc=$(lock_field rockchip_kernel 3) k12=$(lock_field rockchip_kernel 3 | cut -c1-12)
    [ "$(git -C work/kernel rev-parse HEAD)" = "$kc" ] ||
        { echo "source-bundle: work/kernel is not at $kc" >&2; exit 1; }
    git -C work/kernel archive --prefix="linux-rockchip-$k12/" HEAD | xz -9 -T1 > "$S/linux-rockchip-$k12.tar.xz"
    KERNELS="- \`linux-rockchip-$k12.tar.xz\`: rockchip-linux/kernel at $kc. The
  GL-RM1PE's and GL-RM4PE's kernel is this tree with \`kernel/stable/\`, \`kernel/dts/\`,
  \`kernel/drivers/\` and \`kernel/patches/\` applied by \`scripts/kernel-prepare.sh\`."
    ;;
esac
case " $BOARDS " in *" rmq1 "*)
    lt=$(basename "$(lock_field linux 2)")
    echo "$(lock_field linux 3)  dl/$lt" | sha256sum -c --quiet || { echo "source-bundle: dl/$lt is not the pinned archive" >&2; exit 1; }
    cp "dl/$lt" "$S/"
    KERNELS="$KERNELS${KERNELS:+
}- \`$lt\`: Linux from kernel.org. The GL-RMQ1's kernels are this with the patches,
  driver and device trees in \`kernel/rmq1/\` applied by \`scripts/kernel-rmq1.sh\`."
    ;;
esac

# Target package sources and patches, from each board's legal-info.
for b in $BOARDS; do
    L=work/br-$b-$VARIANT/legal-info
    [ -f "$L/manifest.csv" ] || { echo "source-bundle: $L missing; build $b first" >&2; exit 1; }
    mkdir -p "$S/legal-info/$b"
    cp "$L/manifest.csv" "$L/buildroot.config" "$S/legal-info/$b/"
    for d in "$L"/sources/*/; do
        n=$(basename "$d")
        if [ -d "$S/legal-info/sources/$n" ]; then
            diff -r "$d" "$S/legal-info/sources/$n" >/dev/null ||
                { echo "source-bundle: $n differs between boards" >&2; exit 1; }
        else
            cp -r "$d" "$S/legal-info/sources/$n"
        fi
    done
done

cat > "$S/SOURCE.md" <<EOF
# SecureKVM $V: source

This is the complete source of the SecureKVM $V images for: $BOARDS.

- \`securekvm-$V.tar.xz\`: SecureKVM itself, including the kernel configuration, device
  trees, drivers, patches and the upstream stable merge (\`kernel/\`), the
  Buildroot external tree, skvmd with its vendored Go modules, and the build scripts.
- \`buildroot-$br.tar.xz\`: Buildroot $br.
$KERNELS
- \`legal-info/sources/\`: the source and applied patches of every package in
  the root filesystem, as Buildroot used them. \`legal-info/<board>/manifest.csv\`
  lists them with their licenses.

## Rebuilding

Unpack \`securekvm-$V.tar.xz\` and follow its README ("Building"). Its
\`.version\` and \`.source-date-epoch\` give the build this release's version
and timestamps (there is no \`.git\`), so the images can be compared with the
published ones (\`scripts/repro-check.sh\`). The build
fetches Buildroot, the kernel and the packages from the locations pinned in
\`sources.lock\` and Buildroot; this archive keeps the same source in case
those locations go away.

## Installing a modified version

Build an image and install it with \`scripts/install.sh\` (from the stock
firmware; the GL-RMQ1 has \`scripts/install-rmq1.sh\`, which takes a bundle you
sign), or onto a SecureKVM device with SSH on and your key added
(Settings → Security) with \`scripts/slot.sh\`. Your own build trusts any root
certificate you add to \`keys/update-roots/\`, so it can also take update
bundles you sign yourself (\`keys/README.md\`). See \`docs/ARCHITECTURE.md\`
("Install and recovery").
EOF

out=out/release/securekvm-$V-source.tar
(cd "$S" && $TAR -cf - .) > "$out"
rm -rf "$S"
ls -l "$out"
