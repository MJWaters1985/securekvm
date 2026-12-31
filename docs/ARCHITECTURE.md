# SecureKVM — architecture

A hardened, auditable replacement userland and kernel for KVM-over-IP
devices: the GL.iNet Comet PoE (GL-RM1PE) and Comet PoE 4-port (GL-RM4PE),
both with a Rockchip RV1126B, and the Comet Q (GL-RMQ1) with an Axera
AX620Q. Not affiliated with GL.iNet.

Where this document says nothing about the model, it describes all three.
"HDMI" stands for the video input; on the GL-RMQ1 the video arrives as
DisplayPort over USB-C. What is different there is in
[its own section](#gl-rmq1-comet-q).

## Goals

1. **Nothing phones home.** No vendor cloud, remote terminal, relay or tunnel
   client. The only outbound traffic is time sync (NTS-authenticated NTP,
   configurable) and the DHCP and DNS it needs.
2. **Small, known attack surface.** Few services, all built from source at
   pinned versions. Read-only root filesystem, and a default-deny firewall.
3. **Verifiable.** Builds are reproducible from this repository. Releases are
   signed, and a device can prove it is running a published image.
4. **Publishable.** The repository and release images contain no GL.iNet
   binaries and nothing that cannot be redistributed.
5. **Portable to a future from-scratch build.** Everything above the board
   layer must work unchanged on a mainline kernel.

## Non-goals (project policy)

SecureKVM will **never** include cloud connectivity or remote-access relays.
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
| Encoder interface ----> backend: rkmpp | V4L2 (RMQ1)         |  shared + backend
| Update agent (signed A/B), firewall, hardening, provisioning |  shared
+-------------------------------------------------------------+
| Board layer: kernel tree + config, DTS/DTB, capture driver,  |  per board
|   board data (GPIO lines, LED, button, display, switch)      |
+-------------------------------------------------------------+
| Vendor boot chain (up to and including U-Boot) — left as is  |  untouched
+-------------------------------------------------------------+
```

The shared code talks to hardware only through standard Linux interfaces:

| Function | Interface |
| --- | --- |
| Video capture | V4L2 (capture node; the bridge appears as a V4L2 subdev, queried for the input timings) |
| Audio capture | ALSA (bridge I2S), tinyalsa (BSD-3-Clause) + Opus (BSD-3-Clause) |
| Video encode | RM1PE, RM4PE: Rockchip MPP userspace (Apache-2.0) over `/dev/mpp_service` (`media/media.c`); RMQ1: a V4L2 encoder (`media/media_v4l2.c`) |
| Keyboard / mouse / touch | USB gadget configfs, `/dev/hidgN` |
| Virtual media | configfs `mass_storage` |
| LEDs, buttons | GPIO character device, lines per board in `skvmd/settings/board.go` (ATX power control: not implemented) |
| Port switching (RM4PE) | SecureKVM's `gsv2705` kernel driver (sysfs); the root helper switches, the viewer picks the port |

## Board support

| | RM1PE | RM4PE | RMQ1 |
| --- | --- | --- | --- |
| SoC | RV1126B-P, 64-bit | RV1126B-P, 64-bit | AX620Q, started in 32-bit mode by its bootloader |
| Video input | HDMI: LT6911C → MIPI CSI-2 → rkcif | HDMI: GSV2705 (4-port switch) → GSV1127x → MIPI CSI-2 → rkcif | DisplayPort over USB-C: GSV1127x → MIPI CSI-2 → AX630C capture driver |
| USB to the managed computer | direct | RS2274 multiplexer and per-port switches, moved with the HDMI port | direct, on the same USB-C cable |
| Network | Ethernet | Ethernet | Wi-Fi |
| Virtual media | images uploaded to the KVM | images uploaded to the KVM | images streamed from the browser |
| Confirming on the device | button | button; PIN | touch screen, or button |
| Kernel source | `rockchip-linux/kernel` develop-6.1 + GL's board DTS (see below) | the same kernel; SecureKVM's own GSV1127x and GSV2705 drivers and a DTS derived from the RM1PE's (see RM4PE below) | Linux 6.18 from kernel.org + open drivers and SecureKVM's own DTS (`kernel/rmq1/`) |

### Kernel

This and the next two sections are about the RM1PE and RM4PE.


- Base: Rockchip's `rockchip-linux/kernel` develop-6.1 (GPL-2.0), pinned in
  `sources.lock` (6.1.172), brought to the latest 6.1 stable release
  (6.1.196) by merging upstream's stable tag onto it; the merge, with each
  conflict resolution, is in `kernel/stable/`. Rockchip's develop-6.12
  now supports the RV1126B too; moving to it is a separate port
  (`sources.lock`), and a mainline board layer is a later phase.
- Board files from `gl-inet/kernel-6.1` (pinned commit in `sources.lock`):
  the RM1PE device tree (`kernel/dts/`, GPL-2.0+ OR MIT) and its defconfig
  (`kernel/rm1pe_defconfig`). `kernel-prepare.sh` adds them to the Rockchip
  tree. Changes against GL's DTS, each needed on the newer kernel:
  the LT6911C supplies are `regulator-fixed` (a `gpio-regulator` with no
  switching GPIOs fails to probe), and the watchdog and the ramoops crash log
  are enabled again (Rockchip's newer SoC file disables them, but U-Boot
  starts the watchdog, so the board reset after its timeout).
- Known gaps in GL's published tree (gl-inet/glkvm#152): the shipped LT6911C
  driver is newer than the published one, and the published defconfig is
  missing options. The community project `macpit/glkvm-rm1pe-kernel` (GPL-2.0)
  documents and patches these gaps; its LT6911C and defconfig patches are
  carried, rebased and with credit, in `kernel/patches/` and
  `kernel/rm1pe_defconfig`.
- **Hazard:** the stock init script `S23hdmi` reflashes the HDMI chips'
  firmware (the LT6911C's SPI flash; on the RM4PE, the GSV chips') when the
  driver doesn't report a `version` attribute. We don't ship
  that script, and the installer must never run it.
- Hardening config (`kernel/hardening.config`, phase 1b, KSPP-based): no
  loadable modules (`MODULES=n`); LSMs lockdown (confidentiality), Yama
  (`ptrace_scope=3`) and Landlock; seccomp; KASLR (inactive until the
  bootloader passes a seed), slab freelist randomisation and hardening, page
  allocator shuffling, `init_on_alloc`/`init_on_free`, zeroed call-used
  registers, STACKLEAK (the kernel stack wiped on every return to user
  space; RANDSTRUCT is left out, as a per-build random layout would break
  reproducible builds), `FORTIFY_SOURCE`, list/SG/notifier/credential checks with
  `BUG_ON_DATA_CORRUPTION`, page-table checks, KFENCE, software PAN (the
  Cortex-A53 has no hardware PAN), KPTI, a static (empty) usermode helper;
  no `/dev/mem`, kexec, hibernation, 32-bit compat, user namespaces,
  userfaultfd, io_uring, BPF syscall, perf events, kprobes, ftrace or
  SysRq; debugfs closed; `panic_on_oops`.
  Measured on an RM1PE: capture holds 60 fps and the encoder keeps up.
- Kernel fixes we carry are in `kernel/patches/` (e.g. a NULL dereference in
  `rkcif` reachable with `VIDIOC_REQBUFS` before `S_FMT`, which panicked the
  board).
- Device tree and boot image: the DTB is built from `kernel/dts/`, and
  `mkresource.py` writes the Rockchip resource image U-Boot reads it from.
  Nothing is taken from the owner's device.

### RM4PE

GL hasn't published the RM4PE's kernel sources (its HDMI chips' drivers
or board files), so SecureKVM has its own, written from how the stock
firmware drives the hardware (registers, GPIO lines, power sequence); no
GL code is used. Same SoC, encoder and partition layout as the RM1PE.

- `kernel/drivers/media/i2c/gsv1127x.c`: the HDMI-to-CSI-2 bridge (I2C1,
  0x58) as a V4L2 subdevice for rkcif, like the LT6911C: UYVY over 4 D-PHY
  lanes, DV timings read from the chip (polled, as it has no
  interrupt line: four times a second, or ten times without an input or while
  it changes), a source-change event and the stream stopped when
  the input changes. skvmd finds it by name (`media/input.go`).
- `kernel/drivers/misc/gsv2705.c`: the four-port HDMI switch (I2C3, 0x58)
  and the USB routing. Selecting a port selects the HDMI input and moves
  the KVM's USB device port (keyboard, mouse, virtual media) to the same
  computer. sysfs, root only: `port` (1-4), `ports` (per port: a source on
  its HDMI input, a computer on its USB port) and `firmware`. It never
  writes the chips' firmware.
- Port switching in skvmd (`settings/kvmswitch.go`): the root helper
  disconnects the USB device port, switches, and reconnects it, so the
  computers see the keyboard and mouse unplugged and plugged in; it
  remembers the port in `/data/switch-port` and selects it again at start.
  `GET /api/switch` reads the state (also in `/api/status`), `POST
  /api/switch {"port": n}` switches (audited as `port_switched`). The
  viewer has a menu of the computers, which says where nothing is
  connected.
- Names of the computers (`settings/switchnames.go`, Settings → System →
  Computers): up to 24 characters each, in `/data/switch-names.json`, kept
  by the root helper. It refuses two computers with the same name and
  characters the front display's font lacks. `/api/status` and `/api/switch`
  carry them; the audit log records a switch as `port 3 (name)`.
- Device tree `kernel/dts/rv1126bp-gl-rm4-poe.dts` (+ `-cam.dtsi`): the
  RM1PE's with the GSV chips in place of the LT6911C, the USB host supply
  on its RM4PE pin, and the RM4PE's GPIO lines. Kernel fragment
  `kernel/rm4pe.config` on top of the RM1PE's.
- The RM4PE's front button is on the same GPIO line as the RM1PE's reset
  button. It has no status LED on the RM1PE's lines, so the root helper
  drives no LED there (`settings/board.go`).
- Front button (`buttonwatch.go`, `button/gesture.go`, `portbutton`): a tap
  (under 1 second) chooses the next computer with video or USB connected.
  The choice counts 0.7 seconds after the last tap, so passing a computer
  doesn't connect the keyboard to it. The web service makes the switch, as
  it must stop its typing first: it waits for the choice in the root
  helper's `switch.wait` and audits it as `port_switched`. If it doesn't
  take the choice or carry it out, the root helper switches by itself, so
  the button also works without it. While a change waits for a
  confirmation, a tap does nothing. `/data/button-switch-off` (Settings →
  System → Front button) turns taps off.
- Every switch (`switchTo` in `server.go`) first ends a paste or key
  combination and releases all keys, and drops the viewers' live input
  until 2 seconds after it (`hid.Typer` Stop, Resume and Live).
- Front display: a 172×640 MIPI-DSI panel (one lane, the stock firmware's
  init sequence and timings) with a PWM backlight, mounted as a 640×172
  landscape strip; pages are drawn in landscape and turned a quarter
  clockwise (`skvmd/screen`). U-Boot shows the boot logo from the boot
  image's resource (`logo.bmp`, drawn at build time by `cmd/mklogo` with the
  same code) and the kernel keeps it until the root helper takes the display
  (plain DRM/KMS: one dumb buffer on the DSI connector). Differences from
  the stock tree that this needs: the panel reset is active low (stock relies
  on U-Boot leaving it released), the panel controller's touch side is
  enabled on I2C5 for the keep-alive below, and the backlight PWM also lists
  the stock `rockchip,rk3576-pwm` name, the only one GL's U-Boot knows. The helper shows
  "SecureKVM / Starting…" until skvmd serves, "Waiting for the time" until
  the clock is set, then the date and time in the device's time zone. The
  setting (Settings → System → Front display, `/data/screen.json`) picks the
  time format (24 or 12 hour, with or without seconds), the date format (or
  none), the brightness, and up to eight dimming periods (from/to times and
  a level; 0% turns the backlight off). Text uses the Go fonts
  (golang.org/x/image, BSD). Touches come from the controller's driver as
  the input device "SecureKVM front touch", which only root can read
  (`skvmd/screen/touch_linux.go`). Each touch goes to the PIN lock first
  (`skvmd/pinlock`). If the lock doesn't want it and the owner turned on
  switching by touch (off by default), it shows the four computers and a tap
  on one switches to it. While there is a PIN, that page also has a Lock box.
- Screen controller keep-alive (`kernel/drivers/misc/axs15205.c`, I2C5,
  0x3b): the panel's controller (AXS15205, display and touch in one chip)
  runs firmware that watches for faults such as electrostatic discharge,
  and after one the screen can stay lit but black until the host pulses
  the controller's touch reset line. Without that pulse the RM4PE's screen
  went black after two to three days. The controller's touch side only
  runs once the kernel has set the panel up (U-Boot's setup, which the
  kernel otherwise keeps, is not enough), so the root helper restarts the
  display once at start, and the driver waits for its first answer before
  silence counts. It then asks the controller to
  report that it is alive (twice a second, the interval the stock firmware
  uses) and pulses the reset when the controller sends a fault code
  (0xa0, 0xb0, 0xc0), sends nothing for three checks, or does not answer
  on I2C; repeated resets that don't bring it back back off up to ten
  minutes. The driver passes on the first finger as an input device that
  only root can open. It never writes the
  controller's firmware. sysfs, root only: `status` (state, repairs, the
  last repair's time and reason, the last fault code, the firmware
  version). The root helper reads it every two seconds and, after a
  repair, also turns the display pipeline off and on (the panel's reset
  and init sequence again; on test, that is what brought a silent
  controller back, more than the touch reset alone); Settings → System → Front display shows it, read only.
- Local console (monitor, keyboard and mouse plugged into the KVM itself):
  the HDMI chips pass the selected computer's picture on to the monitor (the
  SoC can't draw there), and the USB ports reach that computer through hubs,
  not through the SoC, so SecureKVM sees neither. The switch driver turns
  them off and on: `local_usb` (two lines and the hub's reset) and
  `local_monitor` (the HDMI side's 5 V, without which there is no capture
  either). They are off until the root helper turns them on at start.
- PIN lock (`pinlock`, Settings → System → PIN lock, off by default): locked,
  the front button only resets the settings, and the local console is off,
  except for the monitor while the web service reports a viewer (every 1.5
  seconds; it counts for 6). The PIN is 4 to 8 digits, typed on the front
  screen; its bcrypt hash and the idle time are in `/data/pin-lock.json`. A
  file that can't be read counts as locked. After three wrong PINs each try
  has to wait, 30 seconds at first and doubling up to 15 minutes, and the screen
  shows the time left in place of the digits; the count
  is saved before a PIN is checked (`/data/pin-fails`), so cutting the power
  doesn't help. The digits can get a new order each time the keypad is shown
  (Settings → System → Front display). It locks at every start of the root helper, from the web
  page or the front screen, and after the idle time without a touch or a
  press of the button, with a warning first. Turning it on, changing the PIN
  and turning it off are asked for on the web page with the web password (and a code if two-factor login is on), and
  take effect when the PIN is typed on the device (`confirm`, like root-level
  changes with the button); a locked device has to be unlocked first, so that a PIN typed to
  unlock approves nothing else. Root-level changes need an unlocked device
  too. It doesn't stop someone who unplugs the computer from the KVM, or who
  resets all settings with the button (15 seconds), which deletes the PIN.
- Build: `scripts/in-container.sh scripts/build-image.sh rm4pe` (Buildroot
  `securekvm_rm4pe_defconfig`; the board layer in
  `br2-external/board/common` is shared and takes the board name).
- Tested on an RM4PE (2026-12-04, first a development image in slot B,
  now a release image installed in slot A and updated by a signed bundle): both
  chips start (each needs over a second after power-up; the GSV1127x
  probes synchronously so rkcif doesn't drop it), capture holds 3840×2160
  at 30 fps, switching moves the input (it locks again about 3 s later),
  and a UDC soft disconnect is enough to move the keyboard and mouse: each
  computer enumerates them within a second (GL's firmware unbinds the USB
  controller instead). The viewer shows the 4K input and changes computers
  from its menu.

### Hardware encoder

Verified on an RM1PE (2026-11-29): Rockchip's **in-tree, GPL** `mpp_service` +
`mpp_rkvenc2` driver (present in `gl-inet/kernel-6.1` but disabled in GL's
defconfig) drives the RV1126B encoder (VEPU511) on its own. Upstream
`rockchip-linux/mpp` (Apache-2.0 / MIT, pinned commit) encodes 1080p H.264 at
~58 fps through it, the same rate as with the vendor modules.

So the RM1PE image uses **no binary vendor modules**: `kmpp`, `kmpp_smart`
and `rockit*` are neither shipped nor copied from the device. Consequences:
- The kernel is no longer pinned to vermagic `6.1.141`; it can follow 6.1
  stable updates.
- Hardening that changes struct layouts is unblocked: `CONFIG_SECURITY`, Yama,
  lockdown, module signing or `CONFIG_MODULES=n` (phase 1b).
- The kernel has no loadable-module support at all (`MODULES=n`).

Without the open driver, the vendor `kmpp.ko` provides `mpp_service` itself;
the in-tree driver and `kmpp` must not be used together.

## Userland

- Upstream Buildroot (the current release's branch, pinned in
  `sources.lock`) with `BR2_EXTERNAL=SECUREKVM`, built in a container,
  aiming for reproducible output. BusyBox init, read-only squashfs root,
  persistent settings on `/data` only.
- KVM server: **skvmd** (`skvmd/`, Go + a small C layer), purpose-built:
  V4L2 capture → Rockchip MPP H.264 → WebRTC (pion, ICE-lite, host
  candidates only, no STUN/TURN/mDNS); USB HID keyboard and absolute mouse
  over configfs, plus a relative boot-protocol mouse while a computer is set to
  use it; HTTPS UI with a strict CSP; login with bcrypt and optional
  TOTP; audit log. One process, no web server or proxy in front.
- Keyboard extras: **paste text** (up to 20,000 characters typed on a US
  or UK layout by the device, with each keystroke waiting until the managed
  computer has read it; slow mode for BIOS screens) and **special keys** (a
  fixed menu of combinations such as Ctrl+Alt+Delete that the browser would
  otherwise keep). Both go through the device, so network delays can't drop
  or reorder keys. Selecting another computer cancels a paste and releases all
  keys before the switch moves, and new ones are refused until it is done.
- Video modes: capture follows the HDMI input. skvmd reads the bridge's
  DV timings (`VIDIOC_SUBDEV_QUERY_DV_TIMINGS`) when the stream starts,
  once a second while frames arrive and ten times a second while they don't, and
  reopens capture and encoder when the mode changes. The
  bitrate scales with the pixel rate (6 Mbit/s at 1080p60, ¼× to 2×) and
  with the chosen quality (25% to 167%); H.264
  level 4.2 up to 1080p60, 5.1 above. Interlaced input is refused.
- Video path: only the newest captured picture is encoded. MPP reads the
  capture's buffer itself (DMA-BUF) if the height is a multiple of 16, and
  gets a copy otherwise. Packets go out in groups, one group a millisecond,
  so that a large picture doesn't overflow the browser's receive buffer
  (`skvmd/stream/pacer.go`). Key frames come after 2 to 20 seconds, depending
  on the bitrate, and at once when a browser asks for one.
- Display mode (EDID, the modes the managed computer offers): SecureKVM
  builds the EDID itself (`skvmd/settings/edid.go`): either "chosen by the
  computer" (a list of common modes, 1080p60 preferred) or one fixed mode
  (resolution and refresh rate, plus 640×480 for firmware screens), all
  within the capture's 300 MHz pixel clock. RM4PE: one setting per computer;
  the GSV1127x keeps the EDID in RAM (loaded through its mailbox by our
  driver's write-only `edid` sysfs file) and the switch passes it to all four
  ports, so the selected computer's EDID is loaded when switching, only when
  it differs (a load makes the computers re-detect the display; the viewer
  shows "switching" until video is back). Unset computers use "chosen by
  the computer". RM1PE: one setting; the LT6911C keeps its EDID in its SPI
  flash (0x18000), which our driver patch writes, reads back and verifies
  only when the owner changes the setting (and only if it differs). Firmware
  and HDCP key areas of the flash are never written, and with no setting the
  bridge's existing EDID is left alone. RMQ1: one setting, loaded like the
  RM4PE's; its modes differ, see [Display modes](#display-modes).
- Time zone: `/etc/localtime` links to `/data/localtime`, which links to
  the chosen IANA zone in the image's `/usr/share/zoneinfo` (no link: UTC).
  The system log and the web page's times follow it; the clock itself stays
  UTC.
- HDMI audio: 48 kHz stereo from the bridge's I2S output, Opus 128 kbit/s in
  20 ms packets, sent as a second track of the same WebRTC stream (so the
  browser lip-syncs it), only while a viewer is connected and the setting is
  on. Capture **must use mmap access**: on this vendor kernel (stock too),
  `read()` access returns one period over and over once the ring has more
  than two periods. RTP timestamps of both tracks follow real time across
  gaps (no signal, resolution change, no sound), or audio/video sync drifts.
- Virtual media (RM1PE, RM4PE; the RMQ1 streams images from the browser
  instead, see its section): images are uploaded through the web page (with progress)
  to the `media` partition, listed, deleted, and attached read-only: `.iso`
  as a CD/DVD drive, other images as a USB disk. The mass-storage function
  joins the USB gadget only while an image is attached. Uploads always leave
  10% of the partition (at least 1 GiB) free.
- Networking: `S40network` (IPv4 DHCP or static, from settings) and udhcpc
  with our own event script; chrony client-only with NTS; dropbear key-only.
- Not shipped: GL cloud (`eco`/`gl-cloud`), `rtty`, `mptun`, `gl-pion`,
  `kvmd-media`, Tailscale, NetBird, ZeroTier, Cloudflare tunnel, Bluetooth,
  SNMP, `ttyd` web terminal, connman, PiKVM/kvmd, nginx, Janus, and the
  stock LED and button daemons.

### Settings

Every user-changeable setting is configurable on the web settings page;
SSH commands (`skvmd passwd`, `skvmd totp`) remain only as recovery paths.
Sections:

| Section | Settings |
| --- | --- |
| Video & audio | Current HDMI input mode and stream state; display mode (EDID) per computer; Sound on/off (on by default; viewers unmute with the Sound button) |
| Screen & input | Video quality; names of the computers; keeping a computer awake; relative mouse; addresses for Wake-on-LAN; keyboard layout for pasted text; own shortcuts; and, saved in the browser only, scrolling, the local pointer and live figures |
| Virtual media | Upload, list, attach (read-only), detach and delete images; RMQ1: attach an image from the computer with the browser, and eject it |
| Network | RMQ1: Wi-Fi network and country (a new network is tried for two minutes and must be kept from the new address, like an address change). Hostname; IPv4 DHCP or static (address/prefix, gateway); DNS servers (override DHCP). Address changes are applied on trial and revert after 120 s unless confirmed from the new address. |
| Time | Time zone; NTP servers (NTS-authenticated defaults, or custom with optional NTS); sync status |
| Security | Automatic logout (after 5 minutes to 12 hours without activity; 30 minutes by default); HTTPS certificate (CSR with an on-device key, install a certificate and key, or self-signed); HTTP→HTTPS redirect (off by default); two-factor login (QR enrollment); web password; SSH login methods (public key on, password off by default; at least one stays on), authorized keys, and the root password (also the serial-console password) |
| Audit log | Recent security events |
| About | Version, copyright and license, source link, credits, support link, and every component in the image with its license text (collected at build time from Buildroot `legal-info`, the kernel, Go and the vendored Go modules) |
| System | Board, kernel version, uptime; status LED on/off (RM1PE: blue while booting, white once skvmd serves, or off); front button and PIN lock (RM4PE); front display (RM4PE, RMQ1: time and date formats, brightness, dimming periods; RM4PE also switching by touch and mixed digits; RMQ1 also rotation and screen timeout); firmware update (signed bundle upload; RMQ1 also its start program); restart; reset all settings |

Changes that need re-authentication (password, two-factor) ask for the
current password (and code) again, so a stolen session cookie is not enough.
Every change is recorded in the audit log.

## Stock features not carried over

Features of the stock firmware that SecureKVM leaves out on purpose, and
why. Each one either opens a path into the device from outside the owner's
network, gives the managed computer (which we treat as untrusted) a way in,
or adds a root-level service the KVM doesn't need. The component-level list
follows in the next section.

| Stock feature | Why it is left out | What to use instead |
| --- | --- | --- |
| Cloud remote access and management (GoodCloud, GL remote access, the cloud-linked mobile app) | Keeps a standing connection to a vendor service that can reach the device. In November 2026 the vendor's cloud was used to install malware on devices. | Your own VPN or firewall in front of the KVM; the web page works in any browser |
| Remote terminal over the cloud (`rtty`) | A root shell reachable through a third party | SSH, key-only and off by default |
| Built-in tunnel and mesh-VPN clients (Tailscale, ZeroTier, NetBird, Cloudflare Tunnel) | Each holds long-lived credentials on the device and an always-on outbound connection that bypasses the owner's firewall; a compromise of the provider or the account reaches the KVM | Run the VPN on a router or another machine you control |
| Web terminal (`ttyd`) | A root shell in the browser: anyone with the web session has root | SSH, key-only and off by default |
| Bluetooth, and Bluetooth "Fingerbot" power-button robots (the RMQ1's Wi-Fi chip has Bluetooth too: its driver here has none) | A radio stack running as root that wakes up for any USB dongle, for a feature that can be done without radios | Wake-on-LAN (see below); ATX power control where the hardware has it |
| USB network, audio, webcam and MTP functions towards the managed computer | Each is a protocol the managed computer can speak to the KVM's kernel | Keyboard, mouse and read-only virtual media only |
| VNC, IPMI and Redfish servers | Extra network protocols with weaker or separate authentication | The HTTPS web page only |
| User scripts run as root at boot, scheduled reboots and cron jobs | Ready-made places for malware to persist and run | None; the root filesystem is read-only |
| SNMP and network discovery (mDNS) | Unauthenticated listeners that advertise the device | None by default |
| Rewriting the HDMI bridge's flash (EDID/firmware updater at boot) | Can leave the HDMI input unusable, and runs closed tools against hardware the KVM depends on | The bridge firmware is never written; the EDID is written by SecureKVM's own driver only when the owner changes the display mode, then verified |
| Online firmware update checks | Contacts a vendor server; updates were checked with MD5 (CVE-2026-32290) | Signed update bundles, uploaded on the web page (Settings → System) or over SSH (`skvmd update`), checked and installed on the device |
| Plain HTTP login, password SSH, a serial console without a password | Credentials in the clear, brute force, physical access without a password | HTTPS only (optional redirect from port 80), key-only SSH, password on the serial console |

Features that are kept, with limits chosen for security:

- **Virtual media** is read-only: the managed computer can't write to a
  stored image, so it can't plant something on an image that is later
  attached to another computer.
- **Paste text** types on the managed computer through the USB keyboard,
  paced by the device. The audit log records that text was typed and its
  length, never the text, which is often a password.
- **Special keys** (Ctrl+Alt+Delete, Alt+Tab, the Windows key and others the
  viewer's browser or computer would keep) are pressed by the device from a
  fixed menu.
- **Wake-on-LAN** wakes the selected computer only, at its saved address, by a
  broadcast on the KVM's own subnet: no free-form addresses, nothing
  inbound, one narrow outbound firewall rule, and an audit entry for each
  wake. Magic packets have no authentication, so anything on that LAN could
  already send one; the limits keep the KVM from becoming a general network
  tool.

## Stock components excluded

Found on stock V1.10.3 of the RM1PE and RM4PE. Every row is left out of the
image or replaced. The RMQ1's stock system wasn't listed in the same way;
SecureKVM takes nothing from it.

| Stock component | Why it goes | Replacement |
| --- | --- | --- |
| connman | Phones home for online checks (`ipv4.connman.net`, observed live) | `S40network` and udhcpc, no connectivity checks |
| ntpd (all interfaces), unauthenticated public pools | Listens on UDP 123; plain NTP can be spoofed | chrony, client-only; NTS-authenticated defaults (Cloudflare, Netnod, PTB); custom servers in settings |
| mdnsd **and** mDNSResponder | Two discovery daemons, extra UDP listeners | None |
| bluetoothd, `gl-bluetooth`, `fgb_auto` | No built-in radio, but the stack runs as root and activates with any USB Bluetooth dongle (used for GL setup and "Fingerbot" power-button robots) | Removed; Bluetooth off in kernel, so a plugged-in dongle does nothing |
| snmpd + SNMP tools | Unneeded network service | Removed |
| ttyd web terminal | Root shell in the browser | Removed (SSH, key-only, opt-in) |
| `S99custom` | Runs any script in `/etc/kvmd/user/scripts` as root at boot — a ready-made persistence hook | Removed |
| `S99-auto-reboot` | Sources scripts from `/userdata/rockchip-test/` if present — another persistence hook | Removed |
| rkipc, rkaiq_3A, librkaiq, librockit | IP-camera/ISP stack, not needed for HDMI | Removed |
| Rockchip test tools (`mpi_*_test`, `rk_mpi_*`, `vpu_api_test`) | Debug tooling | Removed |
| `lt6911c_upgrade` + `S23hdmi` | Rewrites the HDMI chips' flash at boot | Removed; never run |
| ubus, eco runtime, `gl-route-monitor`, `repeater`, `gl_kvm_monitor`, `gl-hw-info.ko` | Vendor glue, closed source | Removed; board data from the device tree and `skvmd/settings/board.go` |
| `led_event_controller`, `input-event-daemon`, `power-key.sh` | Closed or ad-hoc daemons | The LED and the reset button are handled by skvmd's root helper |
| `gl_kvm_gui` (RM4PE screen) | Closed source | skvmd's own boot screen and clock (`skvmd/screen`) |
| USB gadget extras: RNDIS network, UAC2 audio, UVC, MTP | Each one is attack surface reachable from the **managed host**, which we treat as untrusted | Compiled out of the kernel; HID only, plus read-only mass storage while an image is attached |
| HTTP on port 80 | Plaintext login exposure | Closed by default; optional redirect-only listener (Settings → Security) |
| Unauthenticated serial getty | CVE-2026-32291 class | Login required |
| dropbear with password auth | Brute force | Key-only, off by default |
| crond (+ `crond.reboot`) | Scheduled execution as root | Removed |
| Writable overlay over the whole root, writable `/oem`, debugfs mounted | Lets malware persist anywhere | Read-only verified root; `/data` holds allowlisted config only |
| `factory` partition mounted/readable by services | Holds device identity and vendor-cloud credentials | Not mounted; MAC address read once at boot |
| kvmd extras (VNC, IPMI, Redfish, web terminal, shell-command GPIO) | Extra protocols and command execution | Not shipped; skvmd has none of them |

## Security model

What follows holds for the RMQ1 too, except where it names partitions,
slots A and B of the eMMC, or the reset button; its section has the
differences.

- **Root filesystem:** read-only squashfs, checked by dm-verity on every
  read. The hash tree follows the squashfs on the same partition
  (`scripts/verity.py`: SHA-256, 4 KiB blocks, no superblock, the salt
  derived from the image so builds stay reproducible), and its root hash is
  on each slot's built-in kernel command line, where `dm-mod.create` maps
  the partition before the root is mounted (no initramfs). A kernel
  therefore mounts only the root filesystem it was built with, and a
  changed block anywhere fails the read and restarts the device: slot A's
  kernel restarts into slot B once (`dm_verity.restart_cmd=recovery`, a
  small kernel patch), which still holds a good copy, so the device keeps
  working and records `slot_b_running`; slot B's kernel restarts normally,
  into slot A. An update is installed only if slot B's root filesystem is
  mounted through dm-verity. `scripts/check-image.sh` refuses to pack a
  release or bundle whose boot images don't carry its root filesystem's
  hash. Tested on an RM1PE: an update installed and checked itself under
  dm-verity; one flipped byte in slot B's data, and separately in its hash
  tree, made slot B restart into slot A before its services started, while
  the intact slot B kept running. The slot-A fallback was checked by its
  setting only (`/sys/module/dm_verity/parameters/restart_cmd`), as
  corrupting the running slot risks a restart loop if it failed.
- **Updates:** signed bundles (`skvmd update`; format in
  `skvmd/update/bundle.go`, keys in `keys/README.md`), installed to A/B
  slots with automatic fallback. The device trusts offline root
  certificates built into its image; each bundle carries a signing
  certificate issued by such a root (code-signing use only, not revoked)
  and an ECDSA P-384/SHA-384 signature over a manifest that lists the size
  and SHA-256 of every image. The manifest is checked before anything is
  written, and each image is checked against it while it is written and
  again when read back. Bundles for another board, with unknown fields or
  members, or with a lower rollback index than the running version (unless
  the owner overrides it) are refused. Release signing keys are on two
  YubiKeys, each certified by the root; keys can be replaced or revoked
  without any device change. The
  verification is in the existing Go service rather than RAUC, which would
  add glib and OpenSSL to the device. MD5 is never used (cf.
  CVE-2026-32290). Root over SSH can still write unsigned images
  (`slot.sh update <dir>`, for development), as root can do anything; the
  signature is what stands between the web upload and the slots.
- **First run:** no password ships with the image. While no admin password
  exists, and only for the first 15 minutes after the device starts
  (measured on the boot clock, so restarting the service does not reopen
  it), the web page offers to create one. The first browser to do so wins
  (the password file is created exclusively, so a password set over SSH
  meanwhile is never replaced), is logged in, and is taken to the network
  settings as step 2. The audit log records it. After that, or once the
  window has passed, the password can only be set over SSH or the serial
  console (`skvmd passwd`), or the window reopened by restarting the
  device. The trade-off: anyone on the network during those 15 minutes
  could claim the device first, so set it up on a network you trust. No
  proof of physical presence is asked for: the RM1PE has no screen, and its
  only button is the reset. The RMQ1 joins no network until someone sets up
  Wi-Fi on its screen.
- **Settings reset:** holding the button for 10 seconds on the RM1PE (the LED
  blinks blue and white from two seconds in) and the RMQ1, or for 15 seconds
  on the RM4PE, deletes every setting. The screens count down from 3 seconds
  in, on the RM4PE in red, and from 8 while a change waits for its button.
  Letting go earlier cancels. Settings → System does the same with the
  password and code and then the button (see below). It covers every
  setting in `/data` (passwords, two-factor, SSH and host keys, root
  password, network, time, display mode, LED, audio, front display, names of
  the computers, front button, PIN lock, Wi-Fi network, TLS certificate) and
  restarts into first-run setup. The audit log, with an entry for the reset,
  and virtual-media images are kept. So are the images of an update that isn't
  finished: it goes on, or is dropped, after the restart, as after a power
  cut. The RM1PE's
  LT6911C keeps the last EDID written to its flash until the display mode
  is set again. The
  root helper reads the button's GPIO line (`settings/board.go`) directly. Someone with physical access can therefore reset the device and
  claim it during the setup window; physical access already allows that
  through the serial console or the eMMC.
- **Web service sandbox:** skvmd's web service (`skvmd serve`) runs as the
  unprivileged `skvm` user, with no-new-privs, Landlock (read access to
  `/etc`, `/run/net`, `/proc`, `/sys` and the libraries; write access to
  `/data`, the virtual-media directory and `/dev`) and a seccomp deny list
  (`skvmd/sandbox`). Landlock and no-new-privs act on the calling thread
  only, and a Go program already runs on several threads, so
  `sandbox.Enter` applies them on one locked thread and re-executes skvmd
  from it: the new program starts with that one restricted thread and every
  thread it makes inherits the restrictions. The re-executed program checks
  that they hold (no-new-privs set, `/usr/bin` unreadable) before it goes
  on; seccomp, which can cover all threads at once (`TSYNC`), is applied
  after that and blocks `execve` from then on. Privileged work goes to the
  root helper (`skvmd privd`) over a socket.
- **Root-level changes are confirmed on the device:** turning SSH on, allowing
  SSH password login, adding an SSH key, setting the root password and a
  settings reset from the web page give (or can give) root access, so the
  web service, which runs unprivileged, can only ask for them. The root
  helper holds the request for 2 minutes (`skvmd/confirm`) and carries it
  out only when the button is used: on the GL-RM1PE a press under 3
  seconds; on the GL-RM4PE, where a tap changes computers, a hold of 3 to 8
  seconds, so that a taken-over web service can't have its request confirmed
  by someone who only wants the next computer; on the GL-RMQ1 a touch on
  **Confirm** on its screen, or a press like the GL-RM1PE's. The settings
  reset takes longer on all: 15 seconds on the RM4PE and 10 on the others. A
  press or touch counts only for the change that
  waited when it began, and touches in the first second after the page
  appears are ignored. The helper builds the description
  itself from the checked request; the screens of the GL-RM4PE and GL-RMQ1
  show it, and the LED (RM1PE) is blue while it waits. Requests,
  confirmations (and how they were given), expiry and cancelling are in the
  audit log. Replacing the GL-RMQ1's start program needs the same
  confirmation. Taking access away (SSH off,
  removing a key, key-only login) needs no press. So code running as the
  web service cannot give itself root. What it still could do: on the
  GL-RM1PE, which has no screen, swap the change the owner is confirming
  for another just before the owner presses the button for their own; the
  other models' screens show what is being confirmed.
- **PIN lock (RM4PE):** an optional PIN of 4 to 8 digits for people at the
  device (`skvmd/pinlock`). While it is locked, the front button changes
  nothing, no computer can be chosen on the display, and the keyboard, mouse
  and monitor plugged into the KVM are off. During a remote session the
  monitor stays on, because the capture needs that output. It locks at every
  start. Setting, changing or removing the PIN needs the web password (and a
  code if two-factor login is on) and then the PIN on the device, so a
  taken-over web service can't do it. Only the root helper has the PIN, as a
  bcrypt hash. After three wrong tries in a row each next one waits, from 30
  seconds up to 15 minutes, and a restart doesn't end that. A try is saved to
  disk before it is checked, so cutting the power doesn't give a free one. The
  PIN doesn't protect the cables, the power or the 15-second settings reset.
- **Web sessions and streams:** a video, audio and keyboard/mouse stream
  belongs to the login session that opened it and ends with it: logout,
  expiry (a set time without activity, 30 minutes by default, and 12 hours
  at most) or a password change
  disconnects it within 5 seconds and releases any held keys.
- **Access:**
  - Web: password + TOTP, rate limiting, and an audit log.
  - SSH: **off by default**; turned on in Settings → Security, and only
    once a way to log in exists. Port 22 is opened in the firewall only
    while dropbear runs. Key login with keys set in the settings (plain
    keys only, no options); password login only if the owner turns it on,
    and only with a root password set in the settings; key login can be
    turned off. No forwarding of any kind; new connections are
    rate-limited by the firewall.
  - Serial console: password required (cf. CVE-2026-32291).
  - Release images carry **no credentials**: no SSH keys, and the root
    account is locked (no SSH or serial-console root login) until the owner
    sets a root password in the settings. Development images
    (`VARIANT=dev`) take the developer's keys and root password from the
    git-ignored `device/` directory and have SSH on; post-build refuses a
    release image with a root password or keys.
- **Network:** default-deny nftables. Inbound allows 443 (HTTPS), UDP 8443
  (WebRTC media), 80 only answered when the redirect is enabled, and 22 when
  SSH is enabled. Outbound allows only DNS, NTP, NTS key exchange (TCP 4460),
  DHCP, WebRTC replies and Wake-on-LAN (UDP port 9 to 255.255.255.255 only).
  The rules load before the network starts; if
  they fail to load, the network stays down (fail closed). ICMP redirects
  are refused, and SYN cookies keep connections possible during a flood of
  half-open ones.
- **Certificates:** a self-signed certificate is generated on the device on
  first boot. Owners can have their own CA sign a request made on the device
  (the key never leaves it) or install a certificate and key. A broken
  installed certificate falls back to self-signed rather than locking the
  owner out. The device has no outbound TLS clients.
- **Limits:** the boot ROM loads an unsigned U-Boot ("Verified-boot: 0"), so
  verity and signatures protect against remote and runtime tampering, but not
  against someone who can rewrite the eMMC. Full secure boot needs Rockchip
  OTP fuses to be programmed. That step is **irreversible**, so it is
  documented as an optional step for owners and is never done by the installer.

## GL-RMQ1 (Comet Q)

A different platform from the RM1PE and RM4PE, with the same service, web
page, firewall and update format on top. First release: 0.2.1.

| | RMQ1 |
| --- | --- |
| SoC | Axera AX620Q, dual-core Cortex-A53. GL's bootloader starts it in **32-bit** mode, so the whole system is 32-bit ARM. SecureKVM uses one of the two cores. |
| RAM / storage | 512 MiB / 512 MiB SPI NAND flash |
| Kernel | Linux 6.18 (long-term support) from kernel.org, with the patches, driver and device trees in [`kernel/rmq1/`](../kernel/rmq1/README.md) |
| Video in | DisplayPort over the managed computer's USB-C cable → GSV1127x → MIPI CSI-2 → V4L2 |
| Encoder | the chip's H.264 encoder, through a V4L2 driver |
| Sound | the bridge's I2S, 48 kHz |
| Network | Wi-Fi only (AIC8800D80) |
| Screen | round, 360×360, touch |
| Buttons, lights | a RESET button in a pinhole; no status light |

Only the device with hardware version 0xb was tried. The installer refuses
others, such as the GL-RMQ1SE, which has another processor.

### Drivers

- No vendor modules or libraries, and no vendor kernel. The drivers for the
  SoC, capture, encoder and sound are onekvm's published ones (GPL-2.0); the
  Wi-Fi driver is the one its maker AICSemi sent to the Linux wireless list,
  in station mode only and without Bluetooth. It isn't in Linux yet, and its
  code wasn't read line by line in full; nor were the SoC, capture and
  encoder patches.
- The Wi-Fi chip runs its maker's firmware, a closed file that
  linux-firmware distributes. It is the only part of the image without
  source.
- The encoder driver's own device file, which hands out physical memory
  addresses, is removed: skvmd uses the V4L2 interface.
- Kernel hardening as on the other models (`kernel/rmq1/hardening.config`),
  as far as 32-bit ARM has it: there is no kernel address randomisation, page-table
  check or separate kernel page table.
- Measured on a device: 1080p at 59.5 frames per second through capture and
  encoder; 13 MB/s for a streamed image over Wi-Fi without a viewer, 5 MB/s
  with one.

### Wi-Fi

`wpa_supplicant` runs as its own user (`wifi`), with only the two network
capabilities it needs; only root can open its control socket. Networks are
WPA2 or WPA3 with a password, open, or Enhanced Open (OWE); visible or
hidden. The encryption must be AES (CCMP); WEP, WPA1 with TKIP and company
networks with a user name (802.1X) aren't supported. A WPA3-only network is
joined with WPA3 only, with protected management frames.

A network chosen on the screen is saved at once. One chosen on the web page
is tried first, like an address change: unless it is kept from the web page
within two minutes, the previous network comes back. The password is in
`/data/wifi.json`, readable by root only and not encrypted. If the firewall
rules don't load, Wi-Fi stays off.

### Touch screen

The root helper draws it (`skvmd/roundui`, `skvmd/screen/round*.go`); the
web service has no access to it.

- The home page shows the time, the network and the device's address, and
  an orange "Remote Session" while someone has the viewer open.
- A touch opens the settings: Wi-Fi (list, on-screen keyboard, hidden
  networks), rotation in quarter turns, screen timeout (off by default), and
  About. Rotation and timeout can also be set on the web page.
- A root-level change that was asked for on the web page appears with
  **Confirm** and **Cancel**. It wakes a screen that is off.
- There is no PIN lock yet, so anyone at the device can use these pages.
  They can change the network and confirm a waiting change, but not ask for
  one.

### Virtual media: streamed from the browser

The flash is too small for disk images, so this model stores none and
refuses uploads. The image stays on the computer with the browser
(`skvmd/imgstream`, `web/media-worker.js`): the managed computer reads a
part, the KVM asks the page for it over the login's WebSocket, and the page
reads it from the file. In between is Linux's network block device
(`/dev/nbd0`), read-only, whose other end is a socket held by the web
service; it never talks to the network by itself. The managed computer sees
a CD drive (`.iso`) or a USB disk, as on the other models.

If the browser goes away, reads wait up to 20 seconds for it to come back,
then the drive reports an error. An automatic logout doesn't stop the
stream; a logout, a password change, or 12 hours since the login do.

### Flash, slots and starting

GL's partitions before `recovery` stay as they are: loaders, U-Boot,
`logo` (rewritten with SecureKVM's), `factory`, device tree and `kernel` (not
used any more). U-Boot's settings get one change: `bootable=recovery`.

| Area | Holds |
| --- | --- |
| `recovery` | SecureKVM's **start program**: a small Linux kernel with one program (`skvmd/cmd/starter`) |
| the last 415 MiB (UBI) | seven volumes: the start program's state, a kernel for slot A and B, a root filesystem for slot A and B, the settings (`/data`), and room for a new start program |

A start goes like this:

1. U-Boot loads the start program. U-Boot can't fall back between systems by
   itself, which is why this program exists.
2. It picks the preferred slot, checks the signature of the slot's manifest
   (each slot holds the manifest, signature and certificate of the bundle it
   came from) and the kernel against it, and saves that it is trying this
   slot. A slot that fails the check is passed over.
3. It starts the slot's kernel (`kexec`). The hardware watchdog runs across
   the handover, so a kernel that hangs leads back to step 1.
4. The slot's kernel mounts only the root filesystem with the dm-verity hash
   built into it, as on the other models.
5. Once the system has passed its own check (`skvm-update boot`: root
   filesystem verified, services and web page up within 3 minutes and still
   there 30 seconds later), it clears the count.

After three starts without step 5, the start program uses the other slot.
It knows no clock, so it doesn't check the certificate's dates, and it
doesn't check the rollback index: both are checked when an update is
installed.

- **Updates** go to the slot that isn't in use, are started once the write
  has been read back, and stay in use if they pass the check, which here
  includes the network. One restart; nothing is copied afterwards. The slot
  with the previous version stays as it is until the next update.
- **Tried on a device** with a version made to fail: one that hangs used its
  three attempts and the previous version was back in about 3.5 minutes; one
  without a web service failed its check and was back in 4 minutes 20 s.
- **Replacing the start program** (Settings → System → Firmware update, with
  its own signed file, see [keys/README.md](../keys/README.md)): updates
  never do this. The file is checked, confirmed on the screen and put in the
  spare volume. After a restart the old program checks it again and starts
  the new one from memory, once. Only if that works, and it can load a slot,
  does the new one write itself to `recovery` and read it back. A version
  that hangs or fails is thrown away and the old one stays. A power cut
  during the write (3 seconds in our test) leaves a device that needs USB
  recovery.

### Installing and going back

`scripts/install-rmq1.sh` runs on a computer and works over SSH on GL's
firmware. It checks the signed release folder and the signed bundle, then
the device: model, hardware version, a stock version listed in
`scripts/stock-firmware.txt`, the flash layout, and that U-Boot is GL's
own. It copies the bundle to the `media` partition and the start program to
`recovery`, reads both back, and restarts. The start program checks the
bundle's signature again, erases the stock system, creates the volumes,
installs both slots and reads them back. If power fails, it starts over; a
bundle that fails its checks changes nothing and GL's firmware starts again.
`factory`, the loaders and U-Boot are never written.

Tried on a device from GL's 1.8.7 and 1.10.1, and in an emulator with bad
flash blocks, damaged bundles and dozens of interruptions at different
moments.

There is no uninstaller: the stock system is gone. The way back is the
processor's USB mode, which works whatever is in the flash
([RECOVERY.md](RECOVERY.md#back-to-gls-firmware)).

### Display modes

- The bridge shows a picture only if the computer sends it over all four
  DisplayPort lanes. Computers use as few as the picture needs, and up to a
  pixel clock of 108 MHz two are enough. So every mode the KVM offers has at
  least 120 MHz: smaller ones get a longer horizontal blanking
  (`fourLanes` in `skvmd/settings/edid.go`). Size and refresh rate stay the
  same. 640×480, which every display must list, gives no picture.
- The largest mode is 2560×1440 at 60 Hz. The memory set aside for captured
  frames doesn't hold 3840×2160.
- Loading the EDID: the chip's mailbox shares registers with its output
  switch. The driver stops polling during a load, and waits for the first
  mailbox command too; without that the computer now and then read a mixture
  of the old and the new EDID.
- Capture: a stop while the computer sends nothing leaves the capture block in
  a state in which the next start gives no frames. The driver clears it with a
  short start and stop before each start (`kernel/rmq1/patches/0016`).

### Not tried or known to be missing

- Sound at rates other than 48 kHz.
- The video chip sometimes fails to take the computer's signal after a change
  of resolution. It drops the connection after about 6 seconds and the next
  attempt works; the driver doesn't step in.
- Computers other than the one test computer.
- A flash with bad blocks (only in the emulator).

## Install and recovery

This section is about the RM1PE and RM4PE; the RMQ1's is
[above](#flash-slots-and-starting).

- **Slots (RM1PE, eMMC GPT, boot chain untouched):**

  | Slot | Kernel FIT | Root filesystem | Booted |
  | --- | --- | --- | --- |
  | A (installed) | `boot` | `rootfs` (p6) | by default |
  | B (test) | `recovery` | `backup` (p5) | once, with the Rockchip reboot reason `recovery` |

  The kernel command line is built in (`CMDLINE_FORCE`), so the two slots
  are separate kernel builds that differ only in the command line, which
  `kernel-build.sh` writes for each slot (`SLOT=a|b`) from the build's
  dm-verity parameters: the root partition, the root hash and what to do on
  corruption. `root=` is the mapped device (`/dev/dm-0`), and `skvm.root=`
  names the partition, which is how the scripts and `skvm-update` tell the
  slots apart. `build-image.sh` builds the root filesystem, both kernels
  and both boot images together. Settings (`userdata`) and
  virtual-media images (`media`) are shared and survive both.
- **Updating, with automatic fallback** (`skvm-update` on the device;
  `skvmd update install <bundle>` verifies a signed bundle and stages it;
  `scripts/slot.sh update <host> <bundle.skvm>` uploads one over SSH and
  runs it, `slot.sh update <host> <dir>` stages an unsigned development
  build). The web page (Settings → System → Firmware update) uses the same
  path: the service saves the upload to `/data/skvmd/firmware.skvm` (one at
  a time, with 48 MB of `/data` kept free) but never judges it; the root
  helper checks the signature and the page shows what it found (version,
  signer, build time, security level). Installing it takes the web password
  (and code), and the helper installs only the bundle with the manifest
  digest the owner was shown. A refused or installed upload is deleted, as
  is one left over when the service starts. The downgrade override stays
  SSH-only, and an image that trusts no root shows a note instead of the
  upload. The restarts end every session (sessions live only in memory), so
  the page follows them on a progress view that needs no login, counting
  the restarts from whether the device answers; when it is back, logging
  in opens System with the result. Then:
  1. The new build is written to slot B (`backup`, `recovery`), its slot-A
     kernel to `/data/update/boot-a.img`, and `/data/update/state` records
     the expected version and checksums (`skvm-update stage`). Slot A keeps
     running the installed version and is not touched.
  2. Slot B is started once (the Rockchip reboot reason, cleared by U-Boot
     after one use: any later reboot or power cycle returns to slot A).
  3. In slot B, `S99update` checks the new version: the version it expects,
     both skvmd processes up, HTTPS listening and an IPv4 address within 3
     minutes, then the same processes still running 30 s later. A hang is
     ended by the hardware watchdog, which also returns to slot A.
  4. If the check fails, the reason goes to the audit log
     (`update_failed`) and the device restarts into slot A.
  5. If it passes, slot B sets the bootloader's persistent switch: the
     `boot-recovery` command in the bootloader message in `misc` (16 KiB in,
     first 32 bytes; stock U-Boot reports "boot mode: recovery (misc)").
     With it set, every start goes to slot B, so a power cut while slot A is
     being written restarts slot B, which finishes the copy. Slot B then
     writes slot A (`rootfs` from `backup`, `boot` from the staged kernel),
     verifies both, records `update_installed`, clears the switch and
     restarts into slot A.
  6. Found at a start in slot A, a pending check means slot B never
     finished it (power cut, hang): recorded as failed, the update dropped.
  Tested on an RM1PE: two good updates, a bad one (the check failed, slot A
  unchanged), a power cut while slot A was half-written (simulated by
  wiping the start of `boot`: slot B started and repaired it), and a power
  cut during the check. Only the command field of `misc` is ever written;
  the rest (Rockchip's A/B metadata, stock's update path) is left as is.
  `slot.sh install-b` / `test-b` / `install-a` remain for testing a build
  by hand before it is installed.
- **Installing from stock** (`scripts/install.sh root@<kvm> <bundle.skvm |
  release-dir>`, run from a Mac or Linux computer; `scripts/release-dir.sh`
  makes the folder). A signed bundle is first checked on the computer by
  `scripts/verify-bundle.sh` (with `openssl`) against the same rules as
  `skvmd/update/bundle.go`: members and order, the signing certificate's
  chain to `keys/update-roots`, CodeSigning, not a CA, not revoked, P-384,
  the signature over the manifest, the manifest's format and board, and
  each image's size and SHA-256. Its images then go through the same steps
  as a folder's:
  1. Checks the device: a stock RM1PE or RM4PE (`/etc/version`) matching
     the release's board (`securekvm-release`), the exact partition
     sizes, a boot image in `recovery` and an empty or SecureKVM `backup`.
     The stock version must be one listed in `scripts/stock-firmware.txt`
     (or `--any-stock`), and the `uboot` partition must be byte for byte GL's
     `uboot.img` of that version, which every stock update rewrites; a
     changed bootloader is refused with no override, since SecureKVM keeps
     the bootloader it finds. The loader before it (DDR init and SPL) is
     written at the factory, never by updates, and differs between
     production batches, so its hash is shown but not checked.
     Shows what will happen and asks for confirmation.
  2. Writes SecureKVM to slot B (`backup`, `recovery`) and prepares its
     settings folder on `userdata`: a one-time login key, SSH on for the
     install, and an SSH host key made with stock's `dropbearkey` and pinned
     by the installer (so it knows it reaches the system it wrote, not
     whatever answers at that address). Boots slot B once; stock is
     untouched and a power cycle returns to it.
  3. Points the normal boot at slot B's kernel (`boot` ← boot-b, root on
     `backup`) and proves it with a normal reboot. Then writes slot A
     (`rootfs` copied from `backup`, `boot` ← boot-a). Each step leaves a
     default boot that works; a failure says which state the device is in.
  4. Optionally (`--remove-stock`) zeroes `oem` and deletes stock's files on
     `userdata`; by default they stay.
  5. Removes the one-time key and turns SSH off, or leaves it on for
     `--ssh-key FILE`, reboots, and waits for the first-run setup page.
  The device may get a new DHCP address (stock and SecureKVM can be seen as
  different DHCP clients); the installer then finds it by its MAC address
  on the local /24. SecureKVM's DHCP client sends no client identifier, so
  most servers keep the stock lease. Stock's static address and hostname
  are not carried over: SecureKVM starts with DHCP and the hostname
  `securekvm` until they are set in Settings → Network (or the first-run
  page). Every write is read back and compared;
  `uboot`, `misc`, `factory` and `media` are never written. No backup is
  made by default, since GL's firmware download restores everything the
  installer changes; `--full-backup DIR` copies every partition except
  `media` first.
- **Back to stock** (`scripts/uninstall.sh root@<kvm> <GL firmware .img |
  backup dir>`, needs SSH on with your key): reads stock's partitions from
  GL's Rockchip update image (`rkfw-list.py`) or a `--full-backup` folder,
  refuses stock for the other model (`RK_MODEL` in the stock root
  filesystem, read by `squashfs-cat.py`), boots slot B once, writes stock's `rootfs`, `oem` (if present),
  `recovery` and finally `boot`, deletes SecureKVM's settings (unless
  `--keep-settings`) and reboots into stock in the same SSH connection
  (deleting the settings removes the SSH keys). Stock comes back with its
  own settings if they were kept at install time (no `--remove-stock`),
  including a static address; otherwise with factory defaults. `backup` keeps SecureKVM's
  root filesystem (stock doesn't use it); stock's SSH host key differs.
  `slot.sh restore-stock` remains for a developer's own backups.
- **Remaining risk:** an update is proven in slot B before slot A is
  written, so slot A only ever gets a build that just ran. A slot A that
  breaks for another reason (eMMC fault, a change outside the updater) has
  no automatic fallback, since U-Boot has no boot counter. A serial
  console (3.3 V UART, soldered) is the recovery path for that case only;
  installing, updating and the other recovery cases don't need one (see
  [RECOVERY.md](RECOVERY.md)). The vendor's
  web failsafe and USB Maskrom are unreliable on these boards while the boot
  chain is intact (see `macpit/glkvm-rm1pe-kernel` docs/recovery.md);
  Maskrom must be forced in hardware.

## Phases

How the project got here, and what is planned.

1. **RM1PE base** (in progress): kernel from public source, minimal Buildroot
   image, skvmd (video, HID, virtual media, auth, settings), test install
   over SSH with one-shot boot and revert.
   - **1b, kernel hardening** (done, see Kernel above). Moved to Rockchip's
     latest develop-6.1 kernel, and skvmd is sandboxed (unprivileged user,
     seccomp and Landlock, with a root helper), and the STACKLEAK GCC
     plugin is on.
2. **Trustworthy installs and updates** (outline below).
3. **RMQ1** (first release: 0.2.1): Linux 6.18, its own start program,
   installer and touch screen (see GL-RMQ1 above). Still to come: a PIN lock
   for its screen.
4. **RM4PE** (done): own GSV1127x and GSV2705 drivers, device tree
   and port switcher (see RM4PE above). Installed from stock with
   `install.sh` and updated there with a signed bundle.
5. Planned next: Wake-on-LAN, and streaming images from the browser on the
   RM1PE and RM4PE as well, beside uploads.
6. A newer kernel for the RM1PE and RM4PE.

### Phase 2 outline

Goal: a device that only runs images we built and signed, updates without
SSH, and can never be bricked by an update.

1. **Permanent A/B layout.** Done for the RM1PE and RM4PE (see Install and recovery):
   A on `boot`+`rootfs`, B on `recovery`+`backup`, settings on `userdata`.
   Automatic fallback: done (`skvm-update`, the `boot-recovery` bootloader
   message as a persistent switch; see Install and recovery).
2. **dm-verity root.** Done: the squashfs carries a verity hash tree and
   its root hash is on the built-in kernel command line (`dm-mod.create=`,
   no initramfs), so kernel and root filesystem are bound together. A
   modified block makes the read fail and the device restart, from slot A
   into slot B (see Security model).
3. **Signed update bundles.** Bundles and signing done (`skvmd update`,
   `scripts/make-bundle.sh`, `scripts/signing.sh`, `keys/README.md`):
   one file per release with both kernels, the root filesystem and a
   manifest signed by a key certified by an offline root (ECDSA P-384), and
   a rollback index. The **System → Firmware update** settings page (no
   SSH) is done too: it uploads a bundle and hands it to the root helper,
   which verifies and stages it as `skvmd update install` does. The release
   root ("SecureKVM update root 2026", in `keys/update-roots/`) was made
   straight onto encrypted removable media, the only place its key is
   kept, stored offline; two YubiKeys
   each hold a signing key it certified (see `keys/README.md`). An RM1PE
   has installed a bundle signed with one YubiKey, and an RM4PE one signed
   with the other.
4. **Installer.** Done (`install.sh`, `uninstall.sh`; see Install and
   recovery): runs from stock firmware over SSH, refuses other models,
   another partition layout and unknown data in the spare slot, writes
   SecureKVM to the spare slot and boots it once (stock untouched), and
   writes over stock only after SecureKVM has come up; every write is read
   back. Backup is optional (`--full-backup`). The uninstaller restores
   stock from GL's firmware image or that backup. Installs from stock are
   tested on the RM1PE and RM4PE, and an uninstall back to stock followed by a
   reinstall on the GL-RM1PE (2026-12-04). The installer refuses stock versions it
   doesn't know and a `uboot` partition that isn't GL's image of the running
   version (`scripts/stock-firmware.txt`); the factory loader can't be checked
   that way, as it differs between production batches.
5. **Own device tree.** Done: the RM1PE and RM4PE device trees are built
   from source (see Kernel and RM4PE), so release images need nothing from
   the owner's device. The RM1PE's tree
   leaves out GL's factory-data node and the hardware the RM1PE doesn't have
   or SecureKVM doesn't use (Wi-Fi, Bluetooth, touch panel, NPU, AI-ISP,
   display controller, video and JPEG decoders, USB host ports), and names
   the board "GL.iNet GL-RM1PE (SecureKVM)".
6. **Reproducible builds and CI.** Done so far:
   - Every timestamp comes from `SOURCE_DATE_EPOCH`, the last commit's
     time (or `.source-date-epoch` in a copy without `.git`). That covers
     Buildroot (`BR2_REPRODUCIBLE`), the kernel's version string (with a
     fixed build number) and mkimage. Go is built with `-trimpath` and no
     build ID, and the verity salt comes from the image.
   - The build container is tagged by its Containerfile's hash.
   - Each build writes an SPDX 2.3 SBOM (`sbom.spdx.json`, from the
     license index). Release folders carry it with a `SHA256SUMS`, and each
     bundle gets a `.skvm.sha256`.
   - `scripts/repro-check.sh` compares two builds.
   - The build container is pinned: the Debian base image by digest and
     its packages to the snapshot.debian.org archive of the same date.
   - CI (`.github/workflows/check.yml`) runs on every push: gofmt, go vet
     and the Go tests, shell and Python syntax, `check-forbidden.sh` on the
     overlay, and `scripts/test-verity.sh` against veritysetup. The kernel
     hardening check runs in every image build.

   - A second builder on another machine and architecture: an ARM64 Mac
     (Docker Desktop, the tree in a Docker volume rather than a shared
     Mac folder) built byte-identical root filesystems, boot images and
     SBOMs to an x86-64 Linux builder, for 0.1.0-6 and again for the
     Buildroot 2026.11 tree. Two clean builds on one machine also match.
   - A fresh Debian 13 install in a VM, building with Docker instead of
     podman, matched 0.1.0-6 byte for byte too. It found that Docker there
     gives containers an effectively unlimited open-files limit, which
     breaks glibc's build, so `in-container.sh` now sets a fixed one.
   - A git clone and a copy without `.git` (such as the source archive)
     build the same images. The kernel build sets
     `GIT_CEILING_DIRECTORIES`, because Rockchip's MPP driver puts
     `git log` output in its version string and, run from the build
     directory, git otherwise found SecureKVM's own repository (an empty
     string) or none ("unknown").
   - The kernel's `CC_CAN_LINK` is fixed off (`kernel/patches/0007`): the
     kernel otherwise sets it by test-linking with its compiler, which
     succeeds on an ARM64 host and fails with an x86-64 cross compiler.
7. **Release images vs. development images.** Done: `build-image.sh`
   builds the release variant by default. It leaves out v4l-utils, the MPP
   test programs and busybox's hardware, module, swap, account and console
   applets (`board/common/busybox-release.fragment`), and skvmd's
   development flags such as `-no-sandbox`. `VARIANT=dev` adds them back
   (`configs/dev.fragment`, Go build tag `dev`), and its version string
   ends in `-dev`, shown on the About page.
8. **Recovery.** Settings reset: done (see Security model). Recovery steps
   are in [RECOVERY.md](RECOVERY.md); still to do there: test the U-Boot
   step on a board and work out how to force Loader mode. Secure boot (OTP fuses: irreversible, never done by the installer)
   first needs SecureKVM to build and sign its own loader and U-Boot.
