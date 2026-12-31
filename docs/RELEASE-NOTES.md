# SecureKVM release notes

## Unreleased

### Added

Tested on one GL-RM4PE only. See [FEATURES.md](FEATURES.md).

- The web page has full screen, screenshots, names for the computers, own
  shortcuts, a UK layout for pasted text, four levels of video quality and
  scroll settings.
- Small touchpad movements are added up instead of lost, and Firefox passes on
  more keys in full screen.
- A Restart button in Settings, System, and the Keys menu in full screen.
- Touch control, an on-screen keyboard, and a setting that keeps a computer
  awake.
- Phones and tablets can type with their own keyboard.
- A relative mouse for BIOS screens and games, off by default.
- Wake-on-LAN for one saved address per computer.
- GL-RM4PE: the front display can switch computers, off by default. You can set
  how long the computers stay on it.
- The paste box shows how a paste ended, and is empty after each login.
- The paste box can be moved and no longer blocks the page.
- Messages that something worked go away by themselves.
- The last picture is covered when the selected computer sends none.
- Switching is faster: the input is checked more often, and the page shows
  the new picture as soon as it is there.
- The log has the time that each step of a switch takes.
- Smooth video at 2560x1440 and 3840x2160: the encoder reads the picture
  without a copy, and large pictures are sent in small groups of packets.
- The automatic checks also compile and test the main program.
- Never more than four viewers, also when they connect at the same moment. A
  quick reconnect no longer waits for the capture.
- Network changes are applied one at a time, so an undone change stays undone.
- The KVM switches to a computer even if its display data can't be loaded.
- A settings reset during an update no longer drops the update.
- Small fixes in Settings: a message, a time zone, and labels for screen
  readers.
- After a failed update, the page knows if the uploaded file is gone.
- The page says when the connection is lost, and comes back by itself.
- More of the picture stays visible while typing on a device held sideways.
- The buttons are in one bar on top, with a More menu.
- Save data: one choice for the lowest video quality.
- The video stops while nobody sees the page.
- Light or dark colours, and a choice per computer if the video stops in a
  hidden tab.

### Changed

- GL-RM4PE: while there is a PIN and the display can switch computers, the
  right PIN opens the list of computers, and the list has a Lock box.
- GL-RM4PE: turning the PIN lock on, changing the PIN and turning it off also
  need the web password, and a code if two-factor login is on.
- GL-RM4PE: the digits of the PIN can get a new order each time.
- GL-RM4PE: after too many wrong PINs, a touch shows the time left and no
  digits. The digits come back when the time is up.
- GL-RM4PE: deleting all settings with the front button takes 15 seconds
  instead of 10, and the display counts down in red. Letting go cancels it.
- GL-RM4PE: larger OK and Del keys, and a touched key is lit only until the
  finger lifts.
- GL-RM4PE: the computers stay buttons on the bar, with their names. The names
  are set in Settings, Screen & input.
- GL-RMQ1: while the button is held, the round screen counts down to the
  settings reset, which still takes 10 seconds. Not tested on a device.
- Moves of the relative mouse count as activity for the automatic logout, and
  its warning also shows in full screen.

## 0.2.2 (2026-12-29)

For the **GL-RMQ1** only. The GL-RM1PE and GL-RM4PE stay at 0.2.1; nothing
changes for them. If you installed 0.2.1 on a GL-RMQ1, update it: Settings →
System → Firmware update, with the `.skvm` file.

Fixed:

- Display modes other than 1080p at 60 Hz work. Many of them gave no picture:
  the KVM's video chip needs all four lanes of the USB-C cable's DisplayPort
  signal, and computers use only two for small pictures. The KVM now offers
  the small modes in a form that needs all four.
- After a change of the display mode setting the computer sometimes got a
  damaged list of modes, and showed a wrong size or nothing.
- After a change of resolution the picture often came back only at the second
  try, about three seconds later. It now comes with the first.

Changed:

- 3840 × 2160 is no longer offered. The device is made for up to 2560 × 1440
  at 60 Hz and hasn't got the memory for more. If it was selected, the
  setting returns to "Let the computer choose".

Known limits:

- After a change of resolution the KVM's video chip sometimes doesn't take
  the computer's new signal at once, mostly when the computer makes the
  change itself. The picture is then away for about 15 seconds, and returns
  by itself.
- 1920 × 1080 at 30 Hz: some desktops (KDE, for one) use 60 Hz instead.
- All display modes were tried, with one computer.
- The other limits of 0.2.1 below still apply.

## 0.2.1 (2026-12-29)

New: the **GL.iNet Comet Q (GL-RMQ1)**, and fixes for the GL-RM1PE and
GL-RM4PE.

### GL-RMQ1, first release

Everything the GL-RM1PE's firmware does, over one USB-C cable and Wi-Fi:

- The managed computer's picture, sound, keyboard and mouse in the browser,
  with the same login, two-factor codes, audit log, firewall and settings.
- Its round touch screen shows the time, the address and "Remote Session"
  while someone has the viewer open. Wi-Fi is set up there, with an
  on-screen keyboard that also takes hidden networks; or later on the web
  page. The picture can be turned in quarter turns, and the screen can turn
  off by itself.
- Changes that could give root access are confirmed on that screen, which
  shows what is about to change.
- Disk images are streamed from the browser: choose an `.iso` or disk image
  on your computer and the managed computer can start from it. Nothing is
  stored on the KVM. The page has to stay open while the drive is in use.
- Two firmware slots with automatic fallback, signed updates from the web
  page with one restart, and a progress bar on the screen while installing,
  updating and starting.
- Installing needs GL's firmware V1.8.7 or V1.10.1 and **erases it**. There is
  no uninstaller; the way back is over USB. Read
  [Installing on a GL-RMQ1](../README.md#installing-on-a-gl-rmq1) first.

Known limits:

- It was tested on one device with one computer. Display modes other than
  1080p at 60 Hz weren't tried; many don't work. 0.2.2 fixes this, and the
  GL-RMQ1's 0.2.1 package was withdrawn.
- No PIN lock: anyone who can touch the screen can change the Wi-Fi network
  and confirm a waiting change. A PIN lock is planned.
- Starting a computer from a streamed image was tried with a virtual machine
  (BIOS and UEFI), not yet with a computer's own firmware.
- Sound works at 48 kHz only.
- No company Wi-Fi with user names (802.1X).
- The GL-RMQ1SE is not supported.

### All models

- Settings → Security → Automatic logout: choose after how long without
  activity a session ends, from 5 minutes to 12 hours. Only using the mouse
  or keyboard counts now. Before, a page left open counted as activity, so
  it stayed logged in for 12 hours. The page warns in the last minute.
- Turning SSH on without an SSH key is refused at once, with the reason.
  Before, the KVM first asked for a confirmation on the device.
- The last SSH key can be removed while SSH is off.
- Turning SSH off is always in the audit log. It was missing when both login
  methods were unticked at the same time.
- The device no longer accepts route changes (ICMP redirects) from other
  devices on the network. The setting that was meant to refuse them did not
  cover the network interface itself.
- When 16 sessions exist, a new login ends one that has already timed out,
  not the oldest one in use.
- A flood of half-open connections no longer keeps others from connecting
  (SYN cookies).
- Keyboard and mouse messages can't arrive out of order when the KVM has
  several addresses (pion/ice 4.4.11; pion/sctp 1.12.4 and pion/webrtc
  4.2.32 came with it).
- Documentation: the security policy describes how each model confirms
  root-level changes, and the recovery guide says what to do about a
  forgotten PIN.

### GL-RM1PE and GL-RM4PE

- Virtual CDs larger than 2.2 GB, such as most Windows installers, are no
  longer cut off.
- The list of stored images also appears when no SSH key is set.
- A computer that asks a virtual CD drive for something it can't do no
  longer risks a wait of about 30 seconds and a restart of the keyboard and
  mouse. (Seen on the GL-RMQ1; the same fault was in this kernel.)

## 0.2.0 (2026-12-26)

- GL-RM4PE: a tap on the front button changes to the next computer that has
  video or USB connected; several quick taps move on by as many. The front
  screen shows the choice. Settings → System → Front button turns this off.
- GL-RM4PE: the computers can have names (Settings → System → Computers).
  The viewer, the display mode settings, the audit log and the front screen
  show them.
- GL-RM4PE: the viewer chooses the computer from a menu instead of buttons
  1 to 4. It says which inputs have nothing connected.
- GL-RM4PE: because a tap changes computers, confirming a root-level change now takes
  holding the button for 3 to 8 seconds, until the screen says "Let go to
  confirm", not a short press. On the GL-RM1PE it is still a short press.
  Holding for 10 seconds still resets all settings on both.
- GL-RM4PE: a PIN lock for people at the device (Settings → System; off by
  default). While locked, the front button changes nothing and the keyboard,
  mouse and monitor plugged into the KVM are off until the PIN is typed on
  the front touch screen. It locks at every start, from the web page or the
  screen, and, if you choose, after a time without a touch. During a remote
  session the monitor on a locked KVM still shows the computer.
- When the selected computer sends no picture, the viewer says so instead of
  keeping the last picture, which could be another computer's.
- GL-RM1PE: a computer connected after the KVM had started could stay without
  a picture until the display mode was changed. The HDMI input is now read
  again when its first measurement isn't finished.
- The message at the end of a paste no longer disappears at once.
- The page no longer stays blank ("updateState is not defined") when its
  scripts load slowly.
- Linux 6.1.196 (from 6.1.195), Go modules updated.
- Buildroot 2026.11 with its branch's fixes up to 2026-12-23: Dropbear
  2026.95 and a newer glibc 2.44, both with security fixes. SecureKVM's SSH
  host key is Ed25519, so Dropbear's ECDSA timing leak (CVE-2026-146431)
  didn't affect it.

### Security

The first three from nullfieldloop's fork (thank you):

- Changing computers ends a paste or key combination that is still being
  typed. Before, the rest of the text, which can be a password, was typed
  on the new computer.
- Viewers' own keys and clicks are dropped during a change of computer and
  for 2 seconds after it, so they don't reach a computer the viewer doesn't
  see yet.
- Logging out, or a session expiring, empties the paste box, the password
  fields and the certificate key field in the page.
- A press of the button confirms only the change that was waiting when the
  press began, not one that replaced it meanwhile.

### Building

- The build container is on Debian 13 as of 2026-12-18.
- The kernel configuration no longer depends on the build host:
  `CC_CAN_LINK`, which the kernel sets by test-linking a program with its
  compiler (on an ARM64 host the native compiler succeeds, an x86-64
  cross compiler doesn't), is always off. The images were already the
  same; now the configuration is too.

## 0.1.2 (2026-12-17)

The first release since 0.1.0. Version 0.1.1 was tagged but never
released: a build of its tag from a git clone and one from its source
archive gave different kernels (see Building).

- The installer takes the signed update bundle (`.skvm`) in place of the
  install folder's images, and checks it on your computer first: the
  signature, the signing certificate against the SecureKVM root, and every
  image against the signed manifest. `verify-bundle.sh` does the same check
  on its own. Both are in the install folder, with the root certificate.
- GL-RM4PE: a fix for the front screen going black after a few days. The
  screen's controller needs a reset from the host after it detects a fault;
  SecureKVM now checks it twice a second, resets it when needed, and
  restarts the display. Settings → System → Front display shows its state
  and any repairs.
- GL-RM4PE front screen: the day-month date formats have a comma after the
  weekday ("Thursday, 10 December 2026").
- The installer knows GL's GL-RM4PE firmware 1.10.5 (released 14 December
  2026), with its new bootloader.

### Security

From a source review by bcorob (thank you):

- A video and keyboard/mouse stream now ends with the login session that
  opened it. Before, logging out, a session expiring or a password change
  left an already-open stream (and its keyboard and mouse control)
  running.
- Root-level changes need a short press of the reset button on the device:
  turning SSH on, allowing SSH password login, adding an SSH key, setting
  the root password, and a settings reset from the web page. The web
  service, which runs unprivileged, can only ask for them, so taking it
  over no longer gives root by itself. The GL-RM4PE's front screen shows
  what the press will confirm.
- The firewall fails closed: if its rules don't load, the network stays
  down instead of coming up unfiltered.
- The source archive carries `.version` and `.source-date-epoch`, so a
  build from it gets the release's version and timestamps and can be
  compared with the published images. (To rebuild 0.1.0 from its source
  archive, create them first: `v0.1.0` and `1796438949`.) It takes both
  from git, as the image build does, so a stale copy of either file left
  in the checkout can't give the archive a different version or time.
- Devices on 0.1.2 refuse update bundles of 0.1.0 (rollback index 1),
  so a signed older release can't be installed to undo these fixes. The
  owner can still go back on purpose: `skvmd update install
  -allow-downgrade` over SSH.

Also fixed:

- The web service's file-system sandbox (Landlock) now covers all of its
  threads. Landlock and no-new-privs apply to the thread that sets them,
  and the service already ran on several threads at that point, so some of
  its threads kept full file-system access; sometimes the service also
  failed to start once and was restarted. It now sets both on one thread
  and restarts itself from that thread, so every thread it runs on is
  restricted, and checks that they hold before going on.
- SSH uses only its ED25519 host key. Before, a client asking for another
  key type made the device create and offer an RSA or ECDSA key; any such
  keys are removed.
- Settings → Network shows the DNS servers in use: the web service's
  sandbox did not let it read them.

### Updates

- Linux 6.1.195 (from 6.1.193).
- Go 1.27.5, with security fixes in `net/http`, `encoding/json` and
  `mime/multipart`; `golang.org/x/net` 0.65.0, `x/crypto` 0.61.0 and other
  module updates.
- Buildroot 2026.11 (from 2025.02.20), with its own toolchain now on
  GCC 16.2, binutils 2.47 and glibc 2.44 (from GCC 13.4, binutils 2.43.1
  and glibc 2.41). Package updates include BusyBox 1.38.0, Dropbear
  2026.94, nftables 1.1.7, chrony 4.9, GnuTLS 3.8.14, zstd 1.6.0, Opus
  1.6.1 and libcap 2.78.
- The kernel is built with GCC 14.2 (from 12.2): the build container moved
  to Debian 13. Debian 12's cross-compiler lacked the fix for
  CVE-2023-4039, which left `-fstack-protector` without effect for
  variable-sized stack data on 64-bit ARM. The kernel doesn't use
  variable-length arrays, so the practical exposure was small.

### Building

- The build container is Debian 13, and builds on ARM64 hosts as well as
  x86-64 ones. Both give byte-identical images. `in-container.sh` stops
  with a clear message when the tree is on a case-insensitive filesystem,
  such as a default macOS volume.
- The build container gets a fixed open-files limit. Docker on Debian 13
  gives containers an effectively unlimited one, and glibc's build then
  looped forever on a failed step.
- The kernel is the same whether it is built from a git clone or from a
  copy without `.git` (such as the source archive). Rockchip's encoder
  driver puts the output of `git log` into its version string, and in a
  clone that found SecureKVM's own repository; the kernel build now keeps
  git from looking above `work/`.

## 0.1.0 (2026-12-04)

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

On a GL-RM1PE or GL-RM4PE running GL's stock firmware (GL-RM1PE V1.5.1 or
V1.10.3, GL-RM4PE V1.10.3), from a macOS or Linux computer on the same
network. SSH to stock is on by default: `root` with the admin password set
in GL's web page. Download `rm1pe-v0.1.0.tar` or `rm4pe-v0.1.0.tar` for
your model, then:

```sh
tar -xf rm1pe-v0.1.0.tar
sh rm1pe-v0.1.0/install.sh root@<kvm-address> rm1pe-v0.1.0
```

The installer changes nothing until you type `install`, never writes the
bootloader, factory or virtual-media partitions, takes about 5–10 minutes,
and ends with the address of the first-run setup page (open it within 15
minutes; restarting the device gives another 15). No serial console is
needed. The README's "Installing" section has every step and option.

Devices already running SecureKVM: install `securekvm-<board>-v0.1.0.skvm`
in Settings → System → Firmware update.

### Verifying

Update bundles (`.skvm`) are signed under the SecureKVM update root
(`keys/update-roots/securekvm-root-2026.pem`), SHA-256 fingerprint
`D2:6E:10:86:C0:87:5A:D5:43:2B:92:E3:0B:61:52:C8:82:34:83:C6:DE:DF:9F:49:F0:27:F9:49:C9:7A:6C:CB`,
and a device checks that before installing one. For the install folder,
check `SHA256SUMS`. Builds are reproducible (so far confirmed on one build
machine): build this tag yourself and compare with `scripts/repro-check.sh`.

### Known limits

- The GL-RM4PE's local console (a monitor, keyboard and mouse plugged into
  the KVM itself) has only been tried with one set of devices.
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

`securekvm-v0.1.0-source.tar`, published with this release, holds the
complete source of the images: this repository, the pinned Buildroot and
kernel, and every package's source and patches.
