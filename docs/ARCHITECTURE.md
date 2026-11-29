# securekvm — architecture

Working name. A hardened, auditable replacement userland and kernel for
Rockchip RV1126B-based KVM-over-IP devices, starting with the GL.iNet Comet
PoE (GL-RM1PE) and Comet PoE 4-port (GL-RM4PE). Not affiliated with GL.iNet.

## Goals

1. **Nothing phones home.** No vendor cloud, remote terminal, relay or tunnel
   client. The only outbound traffic is NTP, and that is configurable.
2. **Small, known attack surface.** Few services, all built from source at
   pinned versions. Read-only root filesystem, and a default-deny firewall.
3. **Verifiable.** Builds are reproducible from this repository. Releases are
   signed, and a device can prove it is running a published image.
4. **Publishable.** The repository and release images contain no GL.iNet
   binaries and nothing that cannot be redistributed.
5. **Portable to a future from-scratch build.** Everything above the board
   layer must work unchanged on a mainline kernel.

## Non-goals (project policy)

securekvm will **never** include cloud connectivity or remote-access relays.
That covers:
- vendor cloud management (GoodCloud / `gl-cloud` / `eco`, `rtty`, `mptun`, remote-access P2P)
- mesh VPNs and tunnels: Tailscale, NetBird, ZeroTier, Cloudflare Tunnel (`cloudflared`), ngrok and the like
- any feature that registers the device with, or keeps a connection to, a third-party service

Remote access is the owner's job: put the KVM behind your own VPN or
firewall. Changes that add any of the above are not accepted.
`scripts/check-forbidden.sh` enforces this on every image, and the firewall
blocks outbound traffic except DNS and time sync.

## Layers

```
+-------------------------------------------------------------+
| Web UI, auth (password + TOTP), sessions, audit log          |  shared
| KVM server: HID, mass storage, ATX/GPIO, streaming           |  shared
| Encoder interface ----> backend: rkmpp | v4l2-m2m (future)   |  shared + backend
| Update agent (signed A/B), firewall, hardening, provisioning |  shared
+-------------------------------------------------------------+
| Board layer: kernel tree + config, DTS/DTB, capture driver,  |  per board
|   board.yaml (ports, GPIOs, LEDs, buttons, display)          |
+-------------------------------------------------------------+
| Vendor boot chain (idbloader / TF-A / U-Boot) — left as is   |  untouched
+-------------------------------------------------------------+
```

The shared code talks to hardware only through standard Linux interfaces:

| Function | Interface |
| --- | --- |
| Video capture | V4L2 (`rkcif` capture node; the bridge appears as a V4L2 subdev) |
| Video encode | `Encoder` interface; first backend Rockchip MPP userspace (Apache-2.0) over `/dev/mpp_service`, future backend V4L2 M2M |
| Keyboard / mouse / touch | USB gadget configfs, `/dev/hidgN` |
| Virtual media | configfs `mass_storage` |
| ATX power / reset, LEDs, buttons | GPIO character device, named lines from `board.yaml` |
| Port switching (RM4PE) | board plugin behind a `Switch` interface |

## Board support

| | RM1PE | RM4PE |
| --- | --- | --- |
| SoC | RV1126B-P | RV1126B-P |
| HDMI front end | LT6911C → MIPI CSI-2 → rkcif | GSV2705 (4-port switch) + GSV1127x → rkcif |
| Kernel source | `gl-inet/kernel-6.1` (incomplete; see below) | driver for GSV1127x present, board defconfig/DTS **not published** |
| Status | phase 1 | phase 2, blocked on source |

### Kernel

- Base: `gl-inet/kernel-6.1` (GPL-2.0), forwarded to upstream 6.1 stable.
- Known gaps in the published tree (gl-inet/glkvm#152): the shipped LT6911C
  driver is newer than the published one, and the published defconfig is
  missing options. The community project `macpit/glkvm-rm1pe-kernel` (GPL-2.0)
  documents and patches these gaps. We start from its patches, with credit.
- **Hazard:** the stock init script `S23hdmi` reflashes the LT6911C's SPI
  firmware when the driver doesn't report a `version` attribute. We don't ship
  that script, and the installer must never run it.
- Hardening config: module signature enforcement, lockdown=integrity,
  `STRICT_DEVMEM`, no `/dev/mem` or kexec, debugfs off, `IP_MULTICAST` on (for
  mDNS).
- Device tree: phase 1 reads the DTB from the user's own device at install
  time and doesn't redistribute it. Phase 2 writes our own DTS under GPL-2.0.

### Encoder blobs

| Component | License | Use |
| --- | --- | --- |
| `librockchip_mpp` (userspace) | Apache-2.0 | yes, built from source |
| `librga` | Apache-2.0 | only if needed for scaling |
| `kmpp.ko`, `rockit_base.ko` | Dual MIT/GPL | avoid if userspace MPP suffices; else build from source |
| `rockit.ko`, `rockit_osal.ko` | GPL | same |
| `kmpp_smart.ko` | **proprietary** | not shipped |
| `librockit`, `librkaiq` | binary | not shipped (ISP/camera stack, not needed for HDMI) |

The vendor modules are binaries with vermagic `6.1.141`, so phase 1 pins
the kernel to exactly 6.1.141 (gl-inet base 6.1.118 + upstream stable
incrementals + macpit 0001–0002). They are never shipped. The installer
copies them from the user's own device (`scripts/fetch-device-files.sh`).
`scripts/check-vendor-symbols.sh` proves that our kernel exports every symbol
they import.

Open item: confirm whether userspace MPP drives the RV1126B encoder through
`mpp_service` alone. If it does, the vendor modules aren't needed at all.

Module policy, phase 1: lockdown can't be forced, because it would refuse the
unsigned vendor modules. Instead, init loads the needed modules first and then
sets `kernel.modules_disabled=1`, so nothing else can be loaded until reboot.
Phase 2 signs everything and turns on `MODULE_SIG_FORCE` and lockdown.
LSMs (Yama, lockdown, SELinux/AppArmor) also wait for phase 2: they need
`CONFIG_SECURITY`, which changes the layout of core kernel structures that the
binary vendor modules were built against.

## Userland

- Upstream Buildroot LTS with `BR2_EXTERNAL=securekvm`, built in a container,
  aiming for reproducible output.
- KVM server: upstream PiKVM `kvmd` (GPL-3.0) + `ustreamer` + Janus (WebRTC),
  with only the needed plugins. The GL.iNet fork (`gl-inet/glkvm`, GPL-3.0)
  is used as reference for hardware glue only. Replacing `kvmd` with a smaller
  purpose-built server is a later option; the interfaces above keep that open.
- Front end: nginx with TLS only, HSTS, and a strict CSP.
- Not shipped: GL cloud (`eco`/`gl-cloud`), `rtty`, `mptun`, `gl-pion`,
  `kvmd-media`, Tailscale, NetBird, ZeroTier, Cloudflare tunnel, Bluetooth,
  SNMP, `ttyd` web terminal (off unless explicitly enabled), connman (replaced
  by systemd-networkd or ifupdown), and the stock LED and button daemons.

## Stock components excluded

Found on stock V1.10.3 (RM1PE and RM4PE). Every row is left out of the image
or replaced.

| Stock component | Why it goes | Replacement |
| --- | --- | --- |
| connman | Phones home for online checks (`ipv4.connman.net`, observed live) | ifupdown/udhcpc, no connectivity checks |
| ntpd (all interfaces), unauthenticated public pools | Listens on UDP 123; plain NTP can be spoofed | chrony, client-only; NTS-authenticated defaults (Cloudflare, Netnod, PTB); custom servers in settings |
| mdnsd **and** mDNSResponder | Two discovery daemons, extra UDP listeners | None by default; one optional responder |
| bluetoothd, `gl-bluetooth`, `fgb_auto` | No built-in radio, but the stack runs as root and activates with any USB Bluetooth dongle (used for GL setup and "Fingerbot" power-button robots) | Removed; Bluetooth off in kernel, so a plugged-in dongle does nothing |
| snmpd + SNMP tools | Unneeded network service | Removed |
| ttyd web terminal | Root shell in the browser | Removed (SSH, key-only, opt-in) |
| `S99custom` | Runs any script in `/etc/kvmd/user/scripts` as root at boot — a ready-made persistence hook | Removed |
| `S99-auto-reboot` | Sources scripts from `/userdata/rockchip-test/` if present — another persistence hook | Removed |
| rkipc, rkaiq_3A, librkaiq, librockit | IP-camera/ISP stack, not needed for HDMI | Removed |
| Rockchip test tools (`mpi_*_test`, `rk_mpi_*`, `vpu_api_test`) | Debug tooling | Removed |
| `lt6911c_upgrade` + `S23hdmi` | Rewrites the HDMI bridge's flash at boot | Removed; never run |
| ubus, eco runtime, `gl-route-monitor`, `repeater`, `gl_kvm_monitor`, `gl-hw-info.ko` | Vendor glue, closed source | Removed; board data from DT and `board.yaml` |
| `led_event_controller`, `input-event-daemon`, `power-key.sh` | Closed or ad-hoc daemons | Small securekvm LED/button service |
| `gl_kvm_gui` (RM4PE screen) | Closed source | Phase 3: own minimal status display |
| USB gadget extras: RNDIS network, UAC2 audio, UVC, MTP | Each one is attack surface reachable from the **managed host**, which we treat as untrusted | HID only by default; mass storage only while an image is attached |
| HTTP on port 80 | Plaintext login exposure | No listener (or a redirect-only listener, configurable) |
| Unauthenticated serial getty | CVE-2026-32291 class | Login required |
| dropbear with password auth | Brute force | Key-only, off by default |
| crond (+ `crond.reboot`) | Scheduled execution as root | Removed |
| Writable overlay over the whole root, writable `/oem`, debugfs mounted | Lets malware persist anywhere | Read-only verified root; `/data` holds allowlisted config only |
| `factory` partition mounted/readable by services | Holds device identity and vendor-cloud credentials | Not mounted; MAC address read once at boot |
| kvmd extras (VNC, IPMI, Redfish, web terminal, shell-command GPIO) | Extra protocols and command execution | Disabled at build time |

## Security model

- **Root filesystem:** squashfs with dm-verity. The root hash lives in the
  signed FIT image.
- **Updates:** RAUC bundles signed with the project key, installed to A/B slots
  with automatic fallback. Nothing installs an unsigned image, and MD5 is
  never used (cf. CVE-2026-32290).
- **Access:**
  - Web: password + TOTP, rate limiting, and an audit log.
  - SSH: key-only and off by default.
  - Serial console: password required (cf. CVE-2026-32291).
- **Network:** default-deny nftables. Inbound allows 443, plus 22 when SSH is
  enabled. Outbound allows only DNS, NTP and NTS key exchange (TCP 4460).
- **Certificates:** a TLS certificate is generated on the device on first boot.
  Users can upload their own, and the device has no outbound TLS clients.
- **Limits:** the boot ROM loads an unsigned U-Boot ("Verified-boot: 0"), so
  verity and signatures protect against remote and runtime tampering, but not
  against someone who can rewrite the eMMC. Full secure boot needs Rockchip
  OTP fuses to be programmed. That step is **irreversible**, so it is
  documented as an optional step for owners and is never done by the installer.

## GL-RMQ1 (Comet Q)

A different platform from the RM1PE and RM4PE.

| | RMQ1 |
| --- | --- |
| SoC | Axera AX620Q (AX620E family), dual-core Cortex-A53 running **32-bit** (armv7l) |
| RAM / storage | 416 MiB usable / 512 MiB SPI NAND (MTD + UBI: squashfs root on ubiblock, ubifs data) |
| Kernel | Axera BSP **4.19.125** (upstream 4.19 is end of life) |
| Video | GSV1127 front end into Axera's proprietary media stack (`ax_*` out-of-tree modules + `libax_*` userspace). **No V4L2 capture or encode nodes.** |
| Network | Wi-Fi only (AIC8800, out-of-tree driver); no Ethernet |
| Recovery | Axera USB download protocol (AXDL); GL publishes a fork of `axdl-rs` (Apache-2.0) |
| Kernel source | None published by GL that we have found (`gl-inet/kernel-4.19` has no Axera support). Axera's `ax620e_bsp_sdk` opens only the application layer. |

Implications:
- The shared userland (policy, hardening, firewall, time, auth, update agent)
  applies as-is, rebuilt for 32-bit ARM with a tighter memory budget.
- Capture and encode need an **Axera backend** behind the encoder interface,
  using the vendor `libax_*` libraries and modules copied from the owner's
  device (not redistributed), like the RM1PE vendor modules.
- Kernel: phase 1 for RMQ1 keeps the stock kernel and boot chain (no source).
  A GPL source request to GL.iNet is the path to a rebuilt, hardened kernel.
- Storage: needs an MTD/UBI flavour of the installer, backup and restore.

## Install and recovery

- **Before installing:** the installer refuses unknown models and firmware
  versions. It also checks that `uboot` and `backup` match known GL hashes and
  that the board is untouched, and it backs up `boot` before writing.
- **Phase 1 install:** runs over SSH from stock firmware. It writes `boot`,
  `rootfs` and `oem`, and leaves the boot chain alone.
- **Recovery:** a serial console (3.3 V UART) is the dependable path. The
  vendor's web failsafe and USB Maskrom are unreliable on these boards while
  the boot chain is intact (see `macpit/glkvm-rm1pe-kernel` docs/recovery.md).
  Maskrom needs to be forced through hardware.

## Phases

1. RM1PE: kernel from public source + hardened config; minimal Buildroot
   image; video, HID, mass storage; installer with backup and revert.
2. Signed A/B updates, dm-verity, own DTS, reproducible-build CI.
3. RMQ1: userland on the stock kernel with an Axera media backend; kernel
   rebuild once GL publishes the source.
4. RM4PE once kernel sources for GSV2705 and the board are available
   (GPL request to GL.iNet, or a clean-room driver).
5. Mainline kernel board layer and V4L2 M2M encoder backend.
