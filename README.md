# SecureKVM

Hardened, auditable firmware for Rockchip RV1126B and RV1126 KVM-over-IP
devices. Targets: GL.iNet Comet PoE (GL-RM1PE), Comet PoE 4-port (GL-RM4PE; in
testing) and Comet (GL-RM1, first version; not the RM1V2).

**Status: early release (v0.2.0).** Tested on one GL-RM1PE, one
GL-RM4PE and one GL-RM1. Installing is reversible (`scripts/uninstall.sh`
puts GL's firmware back), but expect rough edges, and keep GL's firmware
image for your model.

Tried with one set of devices only: the GL-RM4PE's local console (a monitor,
keyboard and mouse plugged into the KVM itself).

Not affiliated with or endorsed by GL.iNet. "GL.iNet" and "Comet" are used
only to identify compatible hardware.

## Why

The stock firmware includes vendor cloud management, a remote terminal
relay, several tunnel clients and closed-source services. In November 2026
the vendor's cloud service was used to install malware on devices. SecureKVM
removes all of that: nothing phones home, every component is built from
pinned public source, and releases are signed.

[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#stock-features-not-carried-over)
lists the stock features that are left out and why, and the limits on the
ones that are kept.

## Layout

| Path | What |
| --- | --- |
| `docs/ARCHITECTURE.md` | Design, licensing, security model, phases |
| `sources.lock` | Every upstream source, pinned to a commit or tag |
| `container/` | Build environment (podman or docker) |
| `kernel/` | Kernel config, board device trees, drivers, patches and the upstream stable merge (`kernel/stable/`) |
| `br2-external/` | Buildroot external tree: board layers, packages, rootfs overlay |
| `skvmd/` | The KVM service (Go, with a small C layer) and its web page |
| `keys/` | Update signing: trusted root certificates, revocations, rollback index |
| `licenses/` | The GPL-3.0 text for the GCC runtime (Buildroot's legal-info keeps only its exception) |
| `scripts/` | Build, install, signing, verification and device helper scripts |

## Building (work in progress)

Needs podman or docker on an x86-64 or ARM64 Linux host (both build
byte-identical images), and about 30 GB free on a case-sensitive
filesystem. On a Mac, build inside a Linux VM: Docker Desktop's sharing
of Mac folders fails parts of the build now and then.

```sh
scripts/in-container.sh scripts/build-image.sh rm1pe     # or rm4pe, rm1
```

This builds the root filesystem, both slots' kernels and both boot images
into `out/<board>/`. `build-image.sh` builds a release image: SSH off, no SSH keys and the root
account locked until the owner sets them up in the web settings. Set
`VARIANT=dev` for a development image with diagnostic tools (`v4l2-ctl`,
MPP tests, i2c tools), skvmd's development flags, SSH on, and your own SSH
keys and root password hash from the git-ignored `device/authorized_keys`
and `device/root-password.hash`. Don't ship development images.

The build needs nothing from your device. The only GL.iNet files in the
repository are the RM1PE board device tree sources in `kernel/dts/` (the
RM4PE's are derived from them) and the RM1PE kernel defconfig
(`kernel/rm1pe_defconfig`), which GL published under GPL-2.0+ OR MIT.
No GL.iNet binaries are used. The RM4PE's HDMI chip drivers are SecureKVM's
own (`kernel/drivers/`).

## Installing

### What you need

- A GL-RM1PE, GL-RM4PE or GL-RM1 running GL's stock firmware, at a version
  listed in [`scripts/stock-firmware.txt`](scripts/stock-firmware.txt)
  (GL-RM1PE: V1.5.1 or V1.10.3; GL-RM4PE: V1.10.3 or V1.10.5; GL-RM1:
  V1.10.3). The installer reads the version from the device and refuses
  others unless you add `--any-stock`.
- SSH to the stock firmware. It is on by default; the login is `root` with
  the admin password you set in GL's web page. Log in once with
  `ssh root@<kvm-address>` first: that checks it and records the device's
  host key, which the installer relies on.
- A macOS or Linux computer on the same network (the same /24 subnet), with
  `ssh`, `ssh-keygen`, `curl` and `openssl` (all are there by default on
  macOS and most Linux systems).
- GL's firmware image for your model (GL's download page), if you may want
  to go back to stock later.

### Steps

1. From the [releases page](https://github.com/MJWaters1985/securekvm/releases),
   download two files for your model: the install folder
   (`rm1pe-<version>.tar` for the Comet PoE, GL-RM1PE, or
   `rm4pe-<version>.tar` for the Comet PoE 4-port, GL-RM4PE) and the signed
   images (`securekvm-rm1pe-<version>.skvm` or
   `securekvm-rm4pe-<version>.skvm`).
2. Unpack the folder, and run its installer on the signed images:

   ```sh
   tar -xf rm1pe-<version>.tar
   sh rm1pe-<version>/install.sh root@<kvm-address> securekvm-rm1pe-<version>.skvm
   ```

   Before it connects, the installer checks the `.skvm` the way a device
   checks an update: the signature, that the signing certificate chains to
   the SecureKVM root certificate, and every image against the signed list.
   It prints the root's fingerprint; compare it with the one under
   [Verifying a release](#verifying-a-release). (v0.1.0's install folder
   predates this check: give it the folder instead,
   `sh rm1pe-v0.1.0/install.sh root@<kvm-address> rm1pe-v0.1.0`, which
   installs the folder's own images, checked against its `SHA256SUMS`.)

   Add `--ssh-key ~/.ssh/id_ed25519.pub` (your public key) to keep SSH on
   for that key. You need SSH to run `uninstall.sh` later, though you can
   also add a key in Settings → Security after installing (confirmed with
   the button on the device).
3. Type stock's root password when asked. The installer checks the device
   (model, stock version, partition layout, and that the bootloader is GL's
   own), shows what it will do, and changes nothing until you type
   `install`.
4. Wait about 5–10 minutes while it writes SecureKVM to the spare slot,
   starts it once, and then writes it over stock. The device restarts twice.
   Until SecureKVM has started once, stock is untouched and unplugging the
   device brings stock back; after that, don't unplug it until the
   installer finishes.
5. Open the address it prints (`https://<address>/`) within 15 minutes and
   create the admin password. The browser warns about the certificate at
   first: SecureKVM makes its own (self-signed) certificate until you
   install one in Settings → Security. If you miss the 15 minutes, restart
   the device to get another 15.
6. Setup continues in Settings → Network: SecureKVM starts with DHCP and
   the hostname `securekvm`, since stock's static address and hostname
   aren't carried over. If the address changes during the install, the
   installer finds the device by its MAC address and prints the new one.

Options: `--remove-stock` also deletes the stock firmware's settings and
vendor files (by default they stay, so going back to stock restores your
GL settings); `--full-backup DIR` copies every partition except media to
DIR first (about 2.3 GB); `sh rm1pe-<version>/install.sh --help` lists
them all. If the installer stops, it says what state the device is in.

To go back to stock, with SSH on in SecureKVM and Python 3 on your computer:
`sh rm1pe-<version>/uninstall.sh root@<kvm-address> <GL firmware .img>`, with
GL's firmware download for the same model. See
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#install-and-recovery).

From a build of your own instead of a release: `scripts/release-dir.sh
<board>` makes the same folder in `out/release/`, and
`scripts/make-bundle.sh` a signed bundle (with your own signing key, which
the installer accepts only if its root is in `update-roots/`; otherwise
install from the folder).

## Updating

An installed device takes signed update bundles (`securekvm-<board>-<version>.skvm`
from the releases page) in Settings → System → Firmware update. It checks the signature before installing, runs
the new version once from its spare slot, and installs it only if that
works; otherwise it goes back to the version it had.

## Verifying a release

Releases are signed under one root certificate,
[`keys/update-roots/securekvm-root-2026.pem`](keys/update-roots/), which
every image trusts. Its SHA-256 fingerprint is:

```
D2:6E:10:86:C0:87:5A:D5:43:2B:92:E3:0B:61:52:C8:82:34:83:C6:DE:DF:9F:49:F0:27:F9:49:C9:7A:6C:CB
```

```sh
openssl x509 -in keys/update-roots/securekvm-root-2026.pem -noout -fingerprint -sha256
shasum -a 256 -c SHA256SUMS                       # in a release folder
shasum -a 256 -c securekvm-<board>-<version>.skvm.sha256
sh verify-bundle.sh securekvm-<board>-<version>.skvm   # in a release folder, or scripts/
```

`verify-bundle.sh` checks a signed bundle as a device does before
installing it (the installer runs it too): only the expected files, a valid
signature from a P-384 code-signing certificate that chains to a root in
`update-roots/` and isn't revoked, a manifest in the expected format, and
each image's size and SHA-256 against it. The root comes with the same
download, so compare the fingerprint it prints with the one above. It
needs `openssl` and works with
OpenSSL and LibreSSL. Install folders from v0.1.2 on carry it.

A device shows a bundle's signer and version before you install it. Builds
are reproducible: two separate builds of v0.2.0 on one machine were
identical, and earlier versions also matched between an x86-64 and an ARM64
builder. Build the release's tag yourself and compare with
`scripts/repro-check.sh <your out/<board>> <release folder>`. See
[keys/README.md](keys/README.md) for how the keys are kept.

## Before you flash anything

You don't need a serial console: installing, updating and everyday use only
need the network. The installer never writes the bootloader, factory data
or virtual-media partitions, and stock keeps starting until SecureKVM has
come up once from the spare slot. Keep GL's firmware image for your model
if you may want to go back to stock (`uninstall.sh`), or let the installer
copy the device first (`--full-backup DIR`). A failed update
or a damaged root filesystem falls back to the other slot by itself, and a
forgotten password is handled by the reset button.

A serial console (3.3 V, needs a soldered wire) is only the last resort if
slot A stops starting for a reason other than an update, such as an eMMC
fault. The vendor's web failsafe and USB recovery don't work on these
boards while the boot chain is intact, so it is the only way back in that
case. See [docs/RECOVERY.md](docs/RECOVERY.md).

## Reporting security problems

Privately, through GitHub's **Report a vulnerability** (Security tab), not
in a public issue. [SECURITY.md](SECURITY.md) has the details and what is
in scope.

## Credits

Kernel source: [rockchip-linux/kernel](https://github.com/rockchip-linux/kernel)
(GPL-2.0), with the RM1PE board files from
[gl-inet/kernel-6.1](https://github.com/gl-inet/kernel-6.1) (GPL-2.0+ OR MIT).
Kernel patches from [macpit/glkvm-rm1pe-kernel](https://github.com/macpit/glkvm-rm1pe-kernel)
(GPL-2.0), which documented the gaps in the published vendor kernel.

## License

Copyright © 2026 Mike Waters. SecureKVM (build scripts, configuration and
skvmd) is licensed under the GNU General Public License, version 2 only; see
[LICENSE](LICENSE). Each bundled component keeps its own license: the
firmware's **Settings → About** page lists every component with its license
text, collected at build time by `scripts/collect-licenses.py`. Each
release also publishes the complete source of its images,
`securekvm-<version>-source.tar` (made by `scripts/source-bundle.sh`): this
repository, the pinned Buildroot and kernel, and every package's source and
patches.

## Support

If you find SecureKVM useful, please consider
[buying me a coffee](https://buymeacoffee.com/mjwaters1985).
