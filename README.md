# SecureKVM

Hardened, auditable firmware for Rockchip RV1126B KVM-over-IP devices.
Targets: GL.iNet Comet PoE (GL-RM1PE) and Comet PoE 4-port (GL-RM4PE; in
testing).

**Status: early release (v0.1.0).** Tested on one GL-RM1PE and one
GL-RM4PE. Installing is reversible (`scripts/uninstall.sh` puts GL's
firmware back), but expect rough edges, and keep GL's firmware image for
your model.

Not tested yet: the GL-RM4PE's local console (a monitor, keyboard and mouse
plugged into the KVM itself, and the button that changes between the local
and remote session). Treat it as unsupported until it is tested.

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

Needs Linux with podman or docker and about 30 GB free.

```sh
scripts/in-container.sh scripts/build-image.sh rm1pe     # or rm4pe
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

From a computer on the same network as a GL-RM1PE or GL-RM4PE running the stock firmware
(with SSH on in the stock web page):

```sh
scripts/release-dir.sh rm1pe                             # after building, or use a release download
scripts/install.sh root@<kvm-address> out/release/rm1pe-<version>
```

It checks the device, asks before changing anything, and ends at the
first-run setup page (open it within 15 minutes). Options: `--remove-stock`
wipes the stock firmware's settings and vendor files, `--ssh-key FILE`
leaves SSH on for your key, `--full-backup DIR` copies the device first.
SecureKVM starts with DHCP and the hostname `securekvm` (stock's static
address isn't carried over); the installer finds the device by its MAC
address if its address changes, and the first-run page can set a static one.
It installs only over stock versions it knows (`scripts/stock-firmware.txt`;
`--any-stock` for others) and refuses a device whose bootloader isn't GL's.
To go back: `scripts/uninstall.sh root@<kvm-address> <GL firmware .img>`
(GL's download for the same model; needs SSH on in SecureKVM with your key). See
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#install-and-recovery).

## Updating

An installed device takes signed update bundles (`.skvm`) from Settings →
System → Firmware update. It checks the signature before installing, runs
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
```

A device shows a bundle's signer and version before you install it. Builds
are reproducible (so far confirmed on one build machine): build the
release's tag yourself and compare with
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
