#!/bin/sh
# Buildroot post-fakeroot hook (runs on the copy that becomes the image,
# after users are created). $1 = that root directory.
# /etc is read-only on the device, so the live shadow file is generated at
# boot by S03accounts from this copy (root password can be changed in the
# web settings).
set -eu
T=$1
install -d -m 0755 "$T/etc/securekvm"
mv "$T/etc/shadow" "$T/etc/securekvm/shadow.base"
chmod 0600 "$T/etc/securekvm/shadow.base"
ln -s ../run/shadow "$T/etc/shadow"
