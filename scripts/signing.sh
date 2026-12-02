#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Keys for signed update bundles (see keys/README.md). Run on an offline
# computer; only the certificates (*.pem) ever leave it.
#
#   scripts/signing.sh new-root <dir> [name]
#       a root key (ECDSA P-384, encrypted with a passphrase you type) and
#       its self-signed certificate, valid 25 years: <dir>/root.key and
#       <dir>/root.pem. root.pem goes in keys/update-roots/; devices trust it.
#   scripts/signing.sh new-signer <root-dir> <dir> [name]
#       a signing key in a file (encrypted) and a certificate for it issued
#       by the root, valid 5 years: <dir>/signer.key, <dir>/signer.pem.
#   scripts/signing.sh issue <root-dir> <csr> <out.pem>
#       issue a signing certificate for a key that lives elsewhere (for
#       example a YubiKey's PIV slot), from its certificate request.
#
# NOENCRYPT=1 leaves keys unencrypted (development/test keys only).
set -eu
die() { echo "signing.sh: $*" >&2; exit 1; }
[ $# -ge 2 ] || { sed -n '4,19p' "$0" >&2; exit 2; }
CMD=$1
shift
command -v openssl >/dev/null || die "openssl not found"

CFG=$(mktemp)
trap 'rm -f "$CFG"' EXIT
config() { # common-name: the request's subject goes in the config, as
	# LibreSSL ignores -subj with prompt = no
	case "$1" in *[!A-Za-z0-9\ ._\(\)-]*|'') die "names may use letters, digits, spaces and . _ ( ) -" ;; esac
	cat > "$CFG" <<EOF
[req]
distinguished_name = dn
prompt = no
[dn]
CN = $1
[v3_root]
basicConstraints = critical, CA:TRUE, pathlen:0
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
[v3_signer]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
EOF
}
config SecureKVM

newkey() { # out
	umask 077
	if [ "${NOENCRYPT:-}" = 1 ]; then
		openssl ecparam -name secp384r1 -genkey -noout | openssl pkcs8 -topk8 -nocrypt -out "$1"
	else
		echo "Choose a passphrase for $1 (keep it with the offline backup):"
		openssl ecparam -name secp384r1 -genkey -noout | openssl pkcs8 -topk8 -v2 aes-256-cbc -out "$1"
	fi
}

serial() { printf '0x%s' "$(openssl rand -hex 16)"; }

issue() { # root-dir csr out (the certificate takes the request's name)
	[ -f "$1/root.key" ] && [ -f "$1/root.pem" ] || die "$1 has no root.key/root.pem"
	openssl req -in "$2" -noout -verify 2>/dev/null || die "$2 is not a valid certificate request"
	openssl x509 -req -in "$2" -CA "$1/root.pem" -CAkey "$1/root.key" -sha384 \
		-days 1826 -set_serial "$(serial)" -extfile "$CFG" -extensions v3_signer -out "$3"
	openssl verify -CAfile "$1/root.pem" "$3" >/dev/null || die "the new certificate does not verify"
	echo "issued $3:"
	openssl x509 -in "$3" -noout -subject -enddate -fingerprint -sha256
}

case "$CMD" in
new-root)
	D=$1 NAME=${2:-SecureKVM update root $(date -u +%Y)}
	[ ! -e "$D/root.key" ] || die "$D/root.key exists"
	mkdir -p "$D"
	config "$NAME"
	newkey "$D/root.key"
	openssl req -new -x509 -key "$D/root.key" -sha384 -days 9131 -set_serial "$(serial)" \
		-config "$CFG" -extensions v3_root -out "$D/root.pem"
	chmod 644 "$D/root.pem"
	echo "root certificate $D/root.pem:"
	openssl x509 -in "$D/root.pem" -noout -subject -enddate -fingerprint -sha256 ;;
new-signer)
	[ $# -ge 2 ] || die "new-signer <root-dir> <dir> [name]"
	R=$1 D=$2 NAME=${3:-SecureKVM release signing $(date -u +%Y)}
	[ ! -e "$D/signer.key" ] || die "$D/signer.key exists"
	mkdir -p "$D"
	config "$NAME"
	newkey "$D/signer.key"
	openssl req -new -key "$D/signer.key" -sha384 -config "$CFG" -out "$D/signer.csr"
	issue "$R" "$D/signer.csr" "$D/signer.pem"
	rm -f "$D/signer.csr" ;;
issue)
	[ $# -ge 3 ] || die "issue <root-dir> <csr> <out.pem>"
	issue "$1" "$2" "$3" ;;
*)
	die "unknown command $CMD" ;;
esac
