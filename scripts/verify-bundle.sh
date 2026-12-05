#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Check a signed SecureKVM update bundle (.skvm) on this computer, the way a
# device checks it before installing:
#
#   sh verify-bundle.sh [options] <bundle.skvm> [board]
#
# Options:
#   --roots DIR      trusted root certificates (*.pem); default: update-roots/
#                    next to this script, or keys/update-roots in the repository
#   --revoked FILE   revoked signing certificates (SHA-256, one per line);
#                    default: update-revoked next to this script, or
#                    keys/update-revoked in the repository, if present
#   --extract DIR    leave the checked images in DIR (used by install.sh)
#
# It checks that the bundle holds exactly the expected members; that the
# signing certificate chains to a trusted root, allows code signing, is not a
# CA, is not revoked and has a P-384 key; that the manifest's signature is
# valid; that the manifest is for a known board (the one given, if any); and
# that each image matches the size and SHA-256 in the signed manifest.
# Needs openssl (OpenSSL or LibreSSL) and tar. Prints what the bundle is and
# who signed it, and exits non-zero if anything doesn't check out.
set -eu

die() { echo "verify-bundle: $*" >&2; exit 1; }
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }

HERE=$(cd "$(dirname "$0")" && pwd)
ROOTS= REVOKED= EXTRACT=
while [ $# -gt 0 ]; do
	case "$1" in
	--roots) ROOTS=${2:?--roots DIR}; shift ;;
	--revoked) REVOKED=${2:?--revoked FILE}; shift ;;
	--extract) EXTRACT=${2:?--extract DIR}; shift ;;
	-h|--help) sed -n '3,23p' "$0"; exit 0 ;;
	-*) die "unknown option $1" ;;
	*) break ;;
	esac
	shift
done
[ $# -ge 1 ] && [ $# -le 2 ] || { sed -n '3,16p' "$0" >&2; exit 2; }
B=$1 WANT=${2:-}
[ -f "$B" ] || die "$B not found"
command -v openssl >/dev/null || die "openssl is needed on this computer"
if [ -z "$ROOTS" ]; then
	for d in "$HERE/update-roots" "$HERE/../keys/update-roots"; do [ -d "$d" ] && { ROOTS=$d; break; }; done
fi
[ -n "$ROOTS" ] && [ -d "$ROOTS" ] || die "no trusted root certificates (--roots DIR)"
if [ -z "$REVOKED" ]; then
	for f in "$HERE/update-revoked" "$HERE/../keys/update-revoked"; do [ -f "$f" ] && { REVOKED=$f; break; }; done
fi

case "$EXTRACT" in ""|/*) ;; *) EXTRACT=$PWD/$EXTRACT ;; esac
case "$ROOTS" in /*) ;; *) ROOTS=$PWD/$ROOTS ;; esac
case "$REVOKED" in ""|/*) ;; *) REVOKED=$PWD/$REVOKED ;; esac
case "$B" in /*) ;; *) B=$PWD/$B ;; esac
W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
trap 'die interrupted' INT TERM HUP

# ---- members: exactly these, in this order, all regular files ----
MEMBERS="manifest.json manifest.sig signer.pem rootfs.squashfs boot-b.img boot-a.img"
[ "$(tar -tf "$B" 2>/dev/null | tr '\n' ' ')" = "$MEMBERS " ] || die "$B is not a SecureKVM update bundle (unexpected members)"
[ "$(tar -tvf "$B" | cut -c1 | tr -d '\n')" = "------" ] || die "$B holds something other than regular files"
mkdir "$W/b"
tar -xf "$B" -C "$W/b" || die "can't unpack $B"
cd "$W/b"
for f in $MEMBERS; do [ -f "$f" ] && [ ! -L "$f" ] && [ -s "$f" ] || die "$f is missing or empty"; done
[ "$(wc -c < manifest.json)" -le 65536 ] && [ "$(wc -c < manifest.sig)" -le 1024 ] &&
	[ "$(wc -c < signer.pem)" -le 65536 ] || die "the bundle's manifest, signature or certificate is too large"

# ---- the signing certificate ----
awk -v d="$W" '/-----BEGIN CERTIFICATE-----/{n++; f=sprintf("%s/cert%d.pem", d, n)} n{print > f} /-----END CERTIFICATE-----/{close(f)}' signer.pem
[ -f "$W/cert1.pem" ] || die "the bundle has no signing certificate"
LEAF=$W/cert1.pem
: > "$W/inter.pem"
for c in "$W"/cert*.pem; do [ "$c" = "$LEAF" ] || cat "$c" >> "$W/inter.pem"; done
openssl x509 -in "$LEAF" -noout -text > "$W/leaf.txt" 2>/dev/null || die "the signing certificate can't be read"
grep -q "CA:TRUE" "$W/leaf.txt" && die "the signing certificate is a CA certificate"
grep -A1 "X509v3 Key Usage" "$W/leaf.txt" | grep -q "Digital Signature" || die "the signing certificate doesn't allow signing"
grep -A1 "X509v3 Extended Key Usage" "$W/leaf.txt" | grep -q "Code Signing" || die "the signing certificate doesn't allow code signing"
grep -qE "secp384r1|P-384" "$W/leaf.txt" || die "the signing key is not ECDSA P-384"

trusted=
for r in "$ROOTS"/*.pem; do
	[ -f "$r" ] || continue
	if [ -s "$W/inter.pem" ]; then
		out=$(openssl verify -CAfile "$r" -untrusted "$W/inter.pem" "$LEAF" 2>&1) || continue
	else
		out=$(openssl verify -CAfile "$r" "$LEAF" 2>&1) || continue
	fi
	case "$out" in *": OK") trusted=$r; break ;; esac
done
[ -n "$trusted" ] || die "the bundle is not signed by a key that chains to a trusted root ($ROOTS)"
fp=$(openssl x509 -in "$LEAF" -noout -fingerprint -sha256 | sed 's/.*=//; s/://g' | tr 'A-F' 'a-f')
if [ -n "$REVOKED" ] && [ -f "$REVOKED" ] && tr 'A-F' 'a-f' < "$REVOKED" | tr -d ' :\r' | grep -qx "$fp"; then
	die "the signing certificate has been revoked ($REVOKED)"
fi
openssl x509 -in "$LEAF" -noout -pubkey > "$W/pub.pem"
openssl dgst -sha384 -verify "$W/pub.pem" -signature manifest.sig manifest.json >/dev/null 2>&1 ||
	die "the bundle's signature is not valid (the manifest was changed or signed with another key)"

# ---- the signed manifest: exactly the format make-bundle.sh writes ----
[ "$(wc -l < manifest.json | tr -d ' ')" = 1 ] || die "the manifest is not in the expected format"
H='[0-9a-f]\{64\}' N='[0-9]\{1,\}'
F="{\"name\":\"[a-z.-]*\",\"size\":$N,\"sha256\":\"$H\"}"
re="^{\"format\":1,\"product\":\"SecureKVM\",\"board\":\"rm[14]pe\",\"compatible\":\"glinet,gl-rm[14]pe\",\"version\":\"[A-Za-z0-9._+-]\{1,64\}\",\"rollback\":$N,\"created\":\"[0-9TZ:-]*\",\"files\":\[$F,$F,$F\]}\$"
grep -q "$re" manifest.json || die "the manifest is not in the expected format (format 1)"
# The whole line matched above, so each key appears once and these are safe.
get() { sed "s/.*\"$1\":\"\{0,1\}\([^\",]*\).*/\1/" manifest.json; }
BOARD=$(get board) VERSION=$(get version) ROLLBACK=$(get rollback)
grep -q "\"board\":\"$BOARD\",\"compatible\":\"glinet,gl-$BOARD\"" manifest.json || die "the manifest's board and hardware don't match"
[ -z "$WANT" ] || [ "$WANT" = "$BOARD" ] || die "this bundle is for the GL-$(echo "$BOARD" | tr a-z A-Z), not the GL-$(echo "$WANT" | tr a-z A-Z)"
check() { # file: its size and sha256 from the manifest, in the expected position
	set -- "$1" "$(tr '{' '\n' < manifest.json | sed -n "s/^\"name\":\"$1\",\"size\":\([0-9]*\),\"sha256\":\"\([0-9a-f]*\)\"}.*/\\1 \\2/p")"
	case "$2" in *" "*) ;; *) die "the manifest doesn't list $1" ;; esac
	[ "$(wc -c < "$1" | tr -d ' ')" = "${2% *}" ] || die "$1 has the wrong size"
	[ "$(sha "$1")" = "${2#* }" ] || die "$1 does not match the signed manifest"
}
grep -q "\"files\":\[{\"name\":\"rootfs.squashfs\",[^]]*},{\"name\":\"boot-b.img\",[^]]*},{\"name\":\"boot-a.img\"," manifest.json ||
	die "the manifest's file list is not as expected"
check rootfs.squashfs
check boot-b.img
check boot-a.img

if [ -n "$EXTRACT" ]; then
	mkdir -p "$EXTRACT"
	mv rootfs.squashfs boot-b.img boot-a.img "$EXTRACT/"
	printf 'SECUREKVM_BOARD=%s\nSECUREKVM_VERSION=%s\nSECUREKVM_ROLLBACK=%s\n' "$BOARD" "$VERSION" "$ROLLBACK" > "$EXTRACT/securekvm-release"
	(cd "$EXTRACT" && for f in rootfs.squashfs boot-b.img boot-a.img securekvm-release; do
		printf '%s  %s\n' "$(sha "$f")" "$f"
	done) > "$W/sums" && mv "$W/sums" "$EXTRACT/SHA256SUMS"
fi

signer=$(openssl x509 -in "$LEAF" -noout -subject | sed 's/^subject= *//')
rootfp=$(openssl x509 -in "$trusted" -noout -fingerprint -sha256 | sed 's/.*=//')
echo "OK: SecureKVM $VERSION for the GL-$(echo "$BOARD" | tr a-z A-Z), rollback index $ROLLBACK"
echo "    signed by $signer"
echo "    under root $(basename "$trusted"), SHA-256 $rootfp"
