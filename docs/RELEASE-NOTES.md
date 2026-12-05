# SecureKVM release notes

## <version> (draft)

The first public release of SecureKVM: hardened, auditable firmware for
the GL.iNet Comet PoE (GL-RM1PE) and Comet PoE 4-port (GL-RM4PE), built
entirely from public source. Not affiliated with or endorsed by GL.iNet.

### What you get

- Remote video, keyboard and mouse in the browser (WebRTC, hardware H.264
  encoding), with audio, and virtual media (USB mass storage from an image
  on the device).
- On the GL-RM4PE: switching between its four HDMI inputs, and the front
  screen.
- Web login with a password and two-factor codes (TOTP), rate limiting and
  an audit log. SSH is off unless you turn it on, and then takes only keys
  you add (a password login is optional).
- A default-deny firewall. Nothing phones home: the only outbound traffic
  is time sync (NTS-capable), DHCP and DNS.
- A read-only root filesystem checked by dm-verity, A/B slots, and signed
  updates that run once from the spare slot before they are installed.
- Every setting in the web page, a first-run setup page, and a reset button
  that restores first-run setup.
- Every component in the image, with its license text, in Settings → About.

### Left out on purpose

The vendor cloud, remote terminal relay, tunnel clients, Bluetooth, and
every closed-source service of the stock firmware.
[docs/ARCHITECTURE.md](ARCHITECTURE.md#stock-features-not-carried-over) has
the full list and the reasons.

### Components

Linux 6.1.193 (Rockchip's 6.1 tree with the upstream stable fixes merged),
Buildroot 2025.02.20 with its own glibc 2.41 and GCC 13.4 toolchain,
BusyBox 1.37.0, dropbear 2026.93, chrony 4.6.1, GnuTLS 3.8.13, nftables
1.1.0 and Go 1.27.4 for skvmd. The full list with versions and licenses is
in each release's `sbom.spdx.json`.

### Installing

From a device running the stock firmware, with SSH on in the stock web
page:

```sh
scripts/install.sh root@<kvm-address> <release folder>
```

The installer changes nothing until you confirm, never writes the
bootloader, factory or virtual-media partitions, and ends at the first-run
setup page (open it within 15 minutes). No serial console is needed. See
the README ("Installing" and "Before you flash anything").

### Verifying

Update bundles (`.skvm`) are signed under the SecureKVM update root
(`keys/update-roots/securekvm-root-2026.pem`), SHA-256 fingerprint
`D2:6E:10:86:C0:87:5A:D5:43:2B:92:E3:0B:61:52:C8:82:34:83:C6:DE:DF:9F:49:F0:27:F9:49:C9:7A:6C:CB`,
and a device checks that before installing one. For the install folder,
check `SHA256SUMS`. Builds are reproducible (so far confirmed on one build
machine): build this tag yourself and compare with `scripts/repro-check.sh`.

### Known limits

- The GL-RM4PE's local console (a monitor, keyboard and mouse plugged into
  the KVM itself) hasn't been tested. Treat it as unsupported.
- ATX power control and Wake-on-LAN aren't implemented yet.
- No secure boot: the boot ROM loads GL's unsigned bootloader, so someone
  who can rewrite the eMMC can replace the firmware. dm-verity and signed
  updates protect against remote and runtime tampering only.
- Going back to stock (`scripts/uninstall.sh`) and reinstalling has been
  tested on the GL-RM1PE only.
- If slot A stops starting for a reason other than an update (an eMMC
  fault, say), recovery needs a serial console, and those steps are
  untested ([docs/RECOVERY.md](RECOVERY.md)).

### Source

`securekvm-<version>-source.tar`, published with each release, holds the
complete source of the images: this repository, the pinned Buildroot and
kernel, and every package's source and patches.
