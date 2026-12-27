# Security policy

SecureKVM is firmware for a device that controls other computers, so
security problems in it matter. Thank you for reporting them.

## Reporting a problem

Report it privately, through GitHub:
**Security → Report a vulnerability** on this repository
([direct link](https://github.com/MJWaters1985/securekvm/security/advisories/new)).
Please don't open a public issue or pull request for it.

Helpful to include:

- the SecureKVM version (Settings → About, or `/etc/securekvm-release`)
  and the board (GL-RM1PE, GL-RM4PE or GL-RM1);
- what an attacker needs (network access to the web page, a login, SSH,
  physical access, the managed computer's USB side, ...) and what they
  gain;
- steps or a proof of concept, and anything you've tried as a fix.

You'll get a reply within a week. Once a fix is ready it ships in a signed
release, and the advisory is published with it, crediting you unless you
ask not to be named.

## Supported versions

Only the latest release gets security fixes. Devices update with the
signed bundle from the releases page (Settings → System → Firmware update).

## In scope

- skvmd: the web page, login, two-factor codes, sessions, the API, video,
  keyboard and mouse, virtual media, settings, updates.
- The image: the firewall, SSH (dropbear) configuration, the services that
  run, file permissions, kernel configuration.
- Update signing and checking: `skvmd/update`, `scripts/make-bundle.sh`,
  `scripts/verify-bundle.sh`, rollback protection.
- The installer and uninstaller (`scripts/install.sh`,
  `scripts/uninstall.sh`), and build reproducibility.
- A bug in a bundled component (the kernel, glibc, GnuTLS, dropbear, a Go
  module, ...) that is reachable on SecureKVM. Problems that are not
  specific to SecureKVM are best also reported to that project.

## Root-level changes

Turning SSH on, allowing SSH password login, adding an SSH key, setting
the root password and resetting the settings from the web page each take
effect only after the button on the device is used (within 2 minutes): on
the GL-RM1PE and GL-RM1 a short press (under 3 seconds), on the GL-RM4PE, where a tap
changes computers, a hold of 3 to 8 seconds. The web service can ask for them but cannot carry them out, so a
compromised web service does not give root by itself. On the GL-RM1PE
and GL-RM1, which have no screen, check in Settings → Audit log what was
confirmed; the GL-RM4PE's front screen shows it before you confirm.

The GL-RM4PE's optional PIN lock restricts people at the device: the front
button and the keyboard, mouse and monitor plugged into the KVM. It doesn't
stop someone from unplugging a computer from the KVM, or from resetting all
settings with the button (10 seconds), which deletes the PIN too.

## Known limits (not vulnerabilities)

These are described in the README and
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md):

- There is no secure boot. The boot ROM loads GL's unsigned bootloader, so
  someone who can rewrite the eMMC (physical access, a serial console, or
  root on the stock firmware before installing) can replace the firmware.
  dm-verity and signed updates protect against remote and runtime
  tampering only.
- The KVM is meant to control the computer it is plugged into: a logged-in
  user can type, click and attach media there by design.
- GL's stock firmware is out of scope; report its problems to GL.iNet.
