# SecureKVM

Hardened, auditable firmware for KVM-over-IP devices: remote control of a
computer's screen, keyboard and mouse in a web browser.

| Device | Network | Computers |
| --- | --- | --- |
| GL.iNet Comet PoE (GL-RM1PE) | Ethernet | one, over HDMI and USB |
| GL.iNet Comet PoE 4-port (GL-RM4PE) | Ethernet | four, over HDMI and USB |
| GL.iNet Comet Q (GL-RMQ1) | Wi-Fi | one, over a single USB-C cable |

**Status: early release (v0.2.1; for the GL-RMQ1 v0.2.2).** Tested on one
device of each model.
Installing is reversible, but expect rough edges, and keep GL's firmware for
your model. The way back differs: the GL-RM1PE and GL-RM4PE have an
uninstaller that works over the network (`scripts/uninstall.sh`); the
GL-RMQ1 has to be recovered over USB
([docs/RECOVERY.md](docs/RECOVERY.md#gl-rmq1)).

Tried with one set of devices only: the GL-RM4PE's local console (a monitor,
keyboard and mouse plugged into the KVM itself), and everything about the
GL-RMQ1, which was added in v0.2.1.

What is planned next: [docs/ROADMAP.md](docs/ROADMAP.md).

## What it looks like

These pictures show the real web page and the real pages of the device's
screen, filled with made-up names, addresses and a drawn computer desktop.

The viewer on a GL-RM4PE, with the menu of its four computers:

![The viewer with a computer's desktop, and buttons for sound, keys, pasting text, virtual media and settings](docs/images/viewer.png)

The GL-RMQ1's touch screen:

![Six pages of the round touch screen: home, Wi-Fi networks, keyboard, settings, rotation and confirming a change](docs/images/rmq1-screen.png)

<details>
<summary>More: confirming a change, streaming a disk image, names and PIN lock</summary>

A change that could give root access takes effect only when it is confirmed
on the device itself:

![A dialog that asks to touch Confirm on the KVM's screen](docs/images/confirm.png)

On the GL-RMQ1 a disk image stays on your computer and is streamed from the
browser:

![The virtual media page with an attached image that is being read](docs/images/virtual-media-stream.png)

On the GL-RM4PE the computers have names, and a PIN can lock the device for
people standing at it:

![The system settings with names for four computers and the PIN lock](docs/images/rm4pe-system.png)

</details>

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
| `docs/FEATURES.md` | The features of the web page and the front display, and what is untested |
| `docs/ROADMAP.md` | What is planned for the next version |
| `sources.lock` | Every upstream source, pinned to a commit or tag |
| `container/` | Build environment (podman or docker) |
| `kernel/` | Kernel config, board device trees, drivers, patches and the upstream stable merge (`kernel/stable/`) of the GL-RM1PE and GL-RM4PE; everything for the GL-RMQ1's kernel in `kernel/rmq1/` |
| `br2-external/` | Buildroot external tree: board layers, packages, rootfs overlay |
| `skvmd/` | The KVM service (Go, with a small C layer) and its web page |
| `keys/` | Update signing: trusted root certificates, revocations, rollback index, start program number |
| `licenses/` | The GPL-3.0 text for the GCC runtime (Buildroot's legal-info keeps only its exception) |
| `scripts/` | Build, install, signing, verification and device helper scripts |

## Building (work in progress)

Needs podman or docker on an x86-64 or ARM64 Linux host (both build
byte-identical images), and about 30 GB free on a case-sensitive
filesystem. On a Mac, build inside a Linux VM: Docker Desktop's sharing
of Mac folders fails parts of the build now and then.

```sh
scripts/in-container.sh scripts/build-image.sh rm1pe     # or rm4pe, rmq1
```

This builds the root filesystem, both slots' kernels and both boot images
into `out/<board>/`, and for the GL-RMQ1 also its start program
(`start.img`). `build-image.sh` builds a release image: SSH off, no SSH keys and the root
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
own (`kernel/drivers/`). The GL-RMQ1 uses Linux from kernel.org with open
drivers and SecureKVM's own board files
([kernel/rmq1/README.md](kernel/rmq1/README.md)). Its Wi-Fi chip needs the
manufacturer's firmware, which comes unchanged from linux-firmware; it is
the only part of any image without source code.

## Installing

This section is for the GL-RM1PE and GL-RM4PE. The GL-RMQ1 is installed
differently: see [Installing on a GL-RMQ1](#installing-on-a-gl-rmq1).

### What you need

- A GL-RM1PE or GL-RM4PE running GL's stock firmware, at a version listed in
  [`scripts/stock-firmware.txt`](scripts/stock-firmware.txt) (GL-RM1PE:
  V1.5.1 or V1.10.3; GL-RM4PE: V1.10.3 or V1.10.5). The installer reads the version
  from the device and refuses others unless you add `--any-stock`.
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
install from the folder). The GL-RMQ1 always needs a signed bundle.

### Installing on a GL-RMQ1

**This erases GL's firmware, its settings, its stored images and its Wi-Fi
network at once.** The GL-RMQ1's storage has no room to keep the stock
system beside SecureKVM, so nothing is tried out first, and there is no
uninstaller. The way back is GL's USB recovery, which needs the device in
your hands and a computer that runs Linux
([docs/RECOVERY.md](docs/RECOVERY.md#back-to-gls-firmware)). Read that
section, and download GL's 1.8.7 USB recovery file, before you start.

You need:

- A GL-RMQ1 with GL's firmware V1.8.7 or V1.10.1, the two versions this was
  tested with. The installer refuses others, and there is no option to
  override that. The similar GL-RMQ1SE is not supported and is refused.
- The device on your Wi-Fi network, and SSH to it as `root` with the admin
  password you set in GL's web page. Log in once with
  `ssh root@<kvm-address>` first, to check it and to record its host key.
- A macOS or Linux computer with `ssh` and `openssl`.
- To use it afterwards: a USB-C port on the managed computer that carries
  video (DisplayPort). The picture, sound, keyboard and mouse all use that
  one cable; there is no HDMI input.

Steps:

1. From the [releases page](https://github.com/MJWaters1985/securekvm/releases),
   download `rmq1-<version>.tar` and `securekvm-rmq1-<version>.skvm`.
2. Unpack the folder and run its installer on the signed images:

   ```sh
   tar -xf rmq1-<version>.tar
   sh rmq1-<version>/install-rmq1.sh root@<kvm-address> securekvm-rmq1-<version>.skvm
   ```

   It checks the folder and the `.skvm` first: both are signed. Compare the
   root's fingerprint it prints with the one under
   [Verifying a release](#verifying-a-release). Then it checks the device
   (model, hardware version, stock version, flash layout and that the
   bootloader is GL's own). Nothing is changed until you type `yes`.
3. The device restarts and installs by itself, with a progress bar on its
   screen. In our tests this took about 3 minutes. GL's logo may stay for a
   while at first. Don't unplug it. If the power fails all the same, the
   installation starts over at the next start.
4. When the screen shows SecureKVM, touch it to set up Wi-Fi: choose your
   network and type its password on the screen. The screen then shows the
   device's address.
5. Open that address (`https://<address>/`) within 15 minutes of the
   device's start and create the admin password. If you miss that, restart
   the device to get another 15 minutes; it remembers the Wi-Fi network.

SSH is off after the installation. Turning it on in Settings → Security is
confirmed by a touch on the device's screen.

## Updating

An installed device takes signed update bundles (`securekvm-<board>-<version>.skvm`
from the releases page) in Settings → System → Firmware update. It checks
the signature before installing, starts the new version from its spare slot,
and keeps it only if that works; otherwise it goes back to the version it
had. The GL-RM1PE and GL-RM4PE then copy the new version over the installed
one, so they restart twice. The GL-RMQ1 restarts once: its two slots are
equal, and the new one simply stays in use.

The GL-RMQ1 has a small **start program** that checks and starts the two
slots. A normal update never touches it. A release that needs a newer one
says so and comes with a second file,
`securekvm-rmq1-start-<number>-<version>.skvm`, for the same page; you
confirm it on the device's screen. That is the one moment when a power cut
can stop the device from starting (it takes about 3 seconds; the way out is
USB recovery).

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
each image's size and SHA-256 against it. The GL-RMQ1's release folder is
signed too, as it holds the start program and the installer's helper:
`sh verify-bundle.sh --folder rmq1-<version>` checks it. The root comes with the same
download, so compare the fingerprint it prints with the one above. It
needs `openssl` and works with
OpenSSL and LibreSSL. Install folders from v0.1.2 on carry it.

A device shows a bundle's signer and version before you install it. Builds
are reproducible: two separate builds of v0.2.0 on one machine were
identical, and earlier versions also matched between an x86-64 and an ARM64
builder (GL-RM1PE and GL-RM4PE). Build the release's tag yourself and compare with
`scripts/repro-check.sh <your out/<board>> <release folder>`. See
[keys/README.md](keys/README.md) for how the keys are kept.

## Before you flash anything

On a GL-RMQ1, read [Installing on a GL-RMQ1](#installing-on-a-gl-rmq1) and
[its recovery](docs/RECOVERY.md#gl-rmq1): the stock system is erased, and
the way back is over USB. The rest of this section is about the GL-RM1PE and
GL-RM4PE.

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

For the GL-RMQ1:
[onekvm/linux-6.18-ax620e](https://github.com/onekvm/linux-6.18-ax620e) and
[onekvm/osdrv-ax620e](https://github.com/onekvm/osdrv-ax620e) (GPL-2.0), the
drivers for its processor, video capture, encoder and sound; AICSemi's Wi-Fi
driver as sent to the Linux wireless list (GPL-2.0); and
[ciniml/axdl-rs](https://github.com/ciniml/axdl-rs) (Apache-2.0), the tool
that writes its flash over USB.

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
