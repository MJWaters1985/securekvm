# securekvm

Hardened, auditable firmware for Rockchip RV1126B KVM-over-IP devices.
First target: GL.iNet Comet PoE (GL-RM1PE). Next: Comet PoE 4-port (GL-RM4PE).

**Status: early development. Not ready to flash.**

Not affiliated with or endorsed by GL.iNet. "GL.iNet" and "Comet" are used
only to identify compatible hardware.

## Why

The stock firmware includes vendor cloud management, a remote terminal
relay, several tunnel clients and closed-source services. In November 2026
the vendor's cloud service was used to install malware on devices. securekvm
removes all of that: nothing phones home, every component is built from
pinned public source, and releases are signed.

## Layout

| Path | What |
| --- | --- |
| `docs/ARCHITECTURE.md` | Design, licensing, security model, phases |
| `sources.lock` | Every upstream source, pinned to a commit or tag |
| `container/` | Build environment (podman or docker) |
| `kernel/` | Kernel hardening config and patches |
| `br2-external/` | Buildroot external tree: board layers, packages, rootfs overlay |
| `scripts/` | Build, verification and device helper scripts |

## Building (work in progress)

Needs Linux with podman or docker and about 30 GB free.

```sh
scripts/backup-device.sh root@<your-kvm>         # stock boot partition (DTB + resource blob), kept in ./device
scripts/in-container.sh scripts/kernel-prepare.sh
scripts/in-container.sh scripts/kernel-build.sh
scripts/in-container.sh scripts/build-image.sh rm1pe
scripts/in-container.sh scripts/build-fit.sh rm1pe
```

Nothing from GL.iNet is redistributed. Files that can't be redistributed
are read from your own device and stay in the git-ignored `device/` directory.

## Before you flash anything

Attach a 3.3 V serial console. On these boards the vendor's web failsafe and
USB recovery don't work while the boot chain is intact, so the serial console
is how you recover.

## Credits

Kernel patches from [macpit/glkvm-rm1pe-kernel](https://github.com/macpit/glkvm-rm1pe-kernel)
(GPL-2.0), which documented the gaps in the published vendor kernel. Kernel
source: [gl-inet/kernel-6.1](https://github.com/gl-inet/kernel-6.1) (GPL-2.0).

## License

Copyright © 2026 Mike Waters. securekvm (build scripts, configuration and
skvmd) is licensed under the GNU General Public License, version 2 only; see
[LICENSE](LICENSE). Each bundled component keeps its own license: the
firmware's **Settings → About** page lists every component with its license
text, collected at build time by `scripts/collect-licenses.py`.

## Support

If securekvm is useful to you, you can
[buy me a coffee](https://buymeacoffee.com/mjwaters1985).
