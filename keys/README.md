# Update signing keys

Devices install only update bundles signed by a key they trust. This folder
holds the public half of that trust, which is built into every image; the
private keys never come near the repository or a networked build machine.

| File | What it is |
| --- | --- |
| `update-roots/*.pem` | Root certificates devices trust (public). Release images take these. |
| `update-revoked` | Optional: SHA-256 fingerprints (hex, one per line) of signing certificates devices refuse, even though a root issued them. |
| `rollback-index` | The rollback index of the next release (see below). |
| `start-index` | The number of the GL-RMQ1's start program (see below). |

Development images (`VARIANT=dev`) also trust the certificates in the
git-ignored `device/update-roots/`, so a developer can sign test bundles
with their own key. A release image with no root in `update-roots/` builds,
with a warning, and refuses every bundle.

## The chain

```
offline root key (25 years)          root.pem in keys/update-roots/, on every device
  └── signing key (5 years)          signer.pem travels inside each bundle
        └── manifest.json            sizes and SHA-256 of every image in the bundle
```

- The **root key** only issues signing certificates. It stays offline,
  encrypted with a passphrase, with an offline backup.
- The **signing key** signs releases. Release signing keys live on
  YubiKeys (PIV slot 9c, generated on the key, PIN and touch for every
  signature), two of them, each with its own certificate from the root. Devices need no change for that, or to
  replace or revoke a signing key: they check that the signing certificate
  chains to a root they trust, allows code signing, and is not listed in
  `update-revoked`.
- All keys are ECDSA P-384 with SHA-384, which every YubiKey 5 supports in
  PIV.

## Making the keys (ideally on an offline computer)

```sh
scripts/signing.sh new-root  <root-dir>                 # root.key + root.pem
scripts/signing.sh new-signer <root-dir> <signer-dir>   # signer.key + signer.pem
```

Each asks for a passphrase. Copy `root.pem` (never `root.key`) into
`keys/update-roots/` and commit it; the next image trusts it.

For a key generated on a YubiKey instead of in a file (with Yubico's
`ykman`, e.g. `uv tool install yubikey-manager`; set a new PIN, PUK and a
PIN-protected management key first with `ykman piv access`):

```sh
ykman piv keys generate -a eccp384 --pin-policy always --touch-policy always 9c pub.pem
ykman piv certificates request -a sha384 -s 'CN=SecureKVM release signing 2026 A' 9c pub.pem signer.csr
scripts/signing.sh issue <root-dir> signer.csr signer.pem     # offline, with the root
ykman piv certificates import 9c signer.pem
```

Keep two YubiKeys, each with its own key and certificate, so losing one
only means revoking its certificate.

## Signing a release

```sh
scripts/make-bundle.sh <signer-dir>/signer.key <signer-dir>/signer.pem
# with a YubiKey:
SIGN_CMD='uv run --script scripts/piv-sign.py' scripts/make-bundle.sh - signer.pem
```

This writes `out/release/securekvm-<board>-<version>.skvm` and checks the
signature against the certificate before finishing. Install it from the
device's web page (Settings → System → Firmware update), or over SSH with
`scripts/slot.sh update <host> <bundle.skvm>`.

## Rollback index

Each image records the rollback index it was built with
(`SECUREKVM_ROLLBACK` in `/etc/securekvm-release`). A device refuses a
bundle whose index is lower than that of the version it runs, so an
attacker cannot install an older, signed release that has a known hole.
Raise `rollback-index` in the release that fixes such a hole. The owner can
still go back deliberately (`skvmd update install -allow-downgrade`, over
SSH).

## The GL-RMQ1's start program

A firmware update never touches the small program that checks the signatures
and starts one of the two slots. It carries its own copy of the update roots
and of `update-revoked`, so a release that changes either should also replace
it. So should one that fixes a fault in it. Raise `start-index` then, and sign
a second file after the build:

```sh
scripts/make-bundle.sh <signer-dir>/signer.key <signer-dir>/signer.pem rmq1 start
```

This writes `out/release/securekvm-rmq1-start-<number>-<version>.skvm`. The
owner uploads it on the same page as an update and confirms it on the device's
screen. A device refuses a number lower than that of its own start program.
Test the file on a real GL-RMQ1 before publishing it: the new program is first
started from memory, which shows that it works, but not that the bootloader
starts it from the flash.

## If a key is lost or exposed

- **Signing key:** add its certificate's fingerprint
  (`openssl x509 -in signer.pem -noout -fingerprint -sha256`, without the
  colons, lower case) to `update-revoked`, issue a new signing certificate,
  and release an update signed with the new key. Devices refuse the old key
  once they run that update.
- **Root key:** add a new root to `update-roots/` and release an update
  signed under the old root that carries both; later releases drop the old
  one. If the old root key itself is in an attacker's hands, devices that
  have not updated still trust it, which is why it stays offline.
