#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Make a signed update bundle from a build (see skvmd/update/bundle.go for
# the format and keys/README.md for the keys):
#   scripts/make-bundle.sh <signer-key> <signer.pem> [board]
#       -> out/release/securekvm-<board>-<version>.skvm (and .skvm.sha256)
# Needs out/<board>/{rootfs.squashfs,boot-a.img,boot-b.img,securekvm-release,verity}
# from one build (scripts/build-image.sh). <signer-key> is a key file (openssl asks for its
# passphrase). SIGN_CMD replaces the signing step for a key that lives in a
# token: it is run with the manifest on stdin and must print the DER
# ECDSA P-384/SHA-384 signature, e.g. with a YubiKey:
#   SIGN_CMD='yubico-piv-tool -a verify-pin -a sign -s 9c -A ECCP384 -H SHA384 -i - -o -'
set -eu
cd "$(dirname "$0")/.."
die() { echo "make-bundle: $*" >&2; exit 1; }
[ $# -ge 2 ] || { sed -n '4,14p' "$0" >&2; exit 2; }
KEY=$1 CERT=$2 BOARD=${3:-rm1pe}
O=out/$BOARD
for f in rootfs.squashfs boot-b.img boot-a.img securekvm-release; do
	[ -s "$O/$f" ] || die "$O/$f missing"
done
scripts/check-image.sh "$O"
[ -s "$CERT" ] || die "$CERT missing"
rel() { sed -n "s/^$1=//p" "$O/securekvm-release"; }
V=$(rel SECUREKVM_VERSION) B=$(rel SECUREKVM_BOARD) RB=$(rel SECUREKVM_ROLLBACK)
[ "$B" = "$BOARD" ] || die "$O was built for '$B'"
echo "$V" | grep -qE '^[A-Za-z0-9._+-]{1,64}$' || die "bad version '$V'"
case "$RB" in ''|*[!0-9]*) die "the build has no rollback index (rebuild it)" ;; esac
case "$BOARD" in
rm1pe) COMPAT=glinet,gl-rm1pe ;;
rm4pe) COMPAT=glinet,gl-rm4pe ;;
*) die "unknown board $BOARD" ;;
esac
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }
size() { wc -c < "$1" | tr -d ' '; }

# The certificate should chain to a root that devices trust.
ok=
for r in keys/update-roots/*.pem device/update-roots/*.pem; do
	[ -f "$r" ] && openssl verify -CAfile "$r" "$CERT" >/dev/null 2>&1 && ok=$r
done
[ -n "$ok" ] || die "$CERT is not issued by any root in keys/update-roots or device/update-roots"
case "$ok" in device/*) echo "note: signed for development images only (root $ok)" ;; esac

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
created=$(date -u +%Y-%m-%dT%H:%M:%SZ)
{
	printf '{"format":1,"product":"SecureKVM","board":"%s","compatible":"%s","version":"%s","rollback":%s,"created":"%s","files":[' \
		"$BOARD" "$COMPAT" "$V" "$RB" "$created"
	sep=
	for f in rootfs.squashfs boot-b.img boot-a.img; do
		printf '%s{"name":"%s","size":%s,"sha256":"%s"}' "$sep" "$f" "$(size "$O/$f")" "$(sha "$O/$f")"
		sep=,
	done
	printf ']}\n'
} > "$W/manifest.json"
if [ -n "${SIGN_CMD:-}" ]; then
	sh -c "$SIGN_CMD" < "$W/manifest.json" > "$W/manifest.sig"
else
	openssl dgst -sha384 -sign "$KEY" -out "$W/manifest.sig" "$W/manifest.json"
fi
openssl x509 -in "$CERT" -pubkey -noout > "$W/pub.pem"
openssl dgst -sha384 -verify "$W/pub.pem" -signature "$W/manifest.sig" "$W/manifest.json" >/dev/null ||
	die "the signature does not match $CERT (wrong key?)"
openssl x509 -in "$CERT" > "$W/signer.pem"
for f in rootfs.squashfs boot-b.img boot-a.img; do ln -s "$PWD/$O/$f" "$W/$f"; done

mkdir -p out/release
OUT=out/release/securekvm-$BOARD-$V.skvm
# Plain ustar, members in the order the device reads them, no extended
# attributes or other extra headers.
if tar --version 2>/dev/null | grep -q 'GNU tar'; then
	tar --format=ustar --dereference --owner=0 --group=0 --numeric-owner -cf "$OUT" -C "$W" \
		manifest.json manifest.sig signer.pem rootfs.squashfs boot-b.img boot-a.img
else
	COPYFILE_DISABLE=1 tar --format ustar -L --no-xattrs --no-mac-metadata --no-acls --uid 0 --gid 0 \
		-cf "$OUT" -C "$W" manifest.json manifest.sig signer.pem rootfs.squashfs boot-b.img boot-a.img
fi
[ "$(tar -tf "$OUT" | tr '\n' ' ')" = "manifest.json manifest.sig signer.pem rootfs.squashfs boot-b.img boot-a.img " ] ||
	die "unexpected members in $OUT"
echo "$OUT ($(size "$OUT") bytes): SecureKVM $V for $BOARD, rollback index $RB"
echo "signed by: $(openssl x509 -in "$CERT" -noout -subject)"
h=$(sha "$OUT")
printf '%s  %s\n' "$h" "$(basename "$OUT")" > "$OUT.sha256" # published with the bundle
echo "sha256 $h (also in $OUT.sha256)"
