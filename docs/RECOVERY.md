# Recovery

The first part is about the GL-RM1PE and GL-RM4PE. The GL-RMQ1 starts
differently and has [its own section](#gl-rmq1).

What to do when a SecureKVM device doesn't come up as it should, from the
cases it handles by itself to the ones that need a serial console.
Installing and using SecureKVM doesn't need a serial console; only the
"Slot A doesn't start" case below does, on the GL-RM1PE and GL-RM4PE. Steps
marked **untested** have not been carried out on an RM1PE yet; read the
whole section before starting one. The RM4PE has the same partition layout
and slots, so the same steps apply; its automatic update path has run, but
none of the manual steps has been tried on one yet.

## Handled automatically

- **A failed update.** An update runs in slot B first and is copied to
  slot A only after it has checked itself; otherwise the device returns to
  the installed version by itself. The outcome is in the audit log
  (`update_installed` or `update_failed`) and on **Settings → System**.
- **A damaged root filesystem.** Every block of the root filesystem is
  checked by dm-verity when it is read. A damaged block in slot A restarts
  the device into slot B once, which holds a good copy; the audit log then
  shows `slot_b_running`. A power cycle starts slot A again, so if that
  keeps happening, reinstall the current version (an update with the same
  bundle, or `scripts/slot.sh update`), which rewrites slot A.

## Locked out, device working

- **Forgotten web password or lost authenticator:** hold the button on
  the device, for 10 seconds on the RM1PE (its LED blinks) and for 15 seconds
  on the RM4PE (its screen counts down). This deletes every
  setting, including the network settings, and restarts into first-run
  setup, which stays open for 15 minutes. Virtual-media images and the
  audit log are kept.
- **Forgotten PIN (GL-RM4PE's PIN lock):** the same 15-second hold, which
  works while the device is locked and deletes the PIN with every other
  setting. The web page can't turn the lock off without the PIN.
- **Without the reset:** over SSH with your key, `skvmd passwd` sets a new
  web password and `skvmd totp disable` turns off two-factor login. The
  same works on the serial console, if a root password was set on the
  Security page (the serial console always asks for it).

## Slot A doesn't start

Power cycling doesn't help here: the bootloader always starts slot A unless
it is told otherwise. Slot B (the `recovery` and `backup` partitions)
normally holds the same version as slot A, so the way back is to make the
bootloader start slot B's kernel by default, then reinstall slot A from
there.

### Serial console

The RM1PE's debug UART (UART2) runs at **1500000 baud, 8N1, 3.3 V**. Never
use a 5 V adapter. Turn off hardware flow control (for example
`tio -b 1500000 -f none /dev/ttyUSB0`, or `screen /dev/ttyUSB0 1500000`
with `-crtscts`); with it on, the console looks dead. The RX pad is very
small and needs a soldered wire. GL doesn't document where the debug UART
pads are, on either board; find them on the board before relying on this.

### Start slot B from U-Boot (untested)

Press Ctrl-C at "Hit key to stop autoboot". Then copy slot B's kernel
(`recovery`) over slot A's (`boot`) in U-Boot:

```
part list mmc 0                    # note the start sector of 'boot' and 'recovery'
mmc read  0x48000000 <recovery-start> 0x10000
mmc write 0x48000000 <boot-start>     0x10000
reset
```

`0x10000` sectors are 32 MiB, the size of both partitions. The device now
starts slot B's kernel by default, with its root on `backup`. Then reinstall
slot A from a computer, with the release folder of that same version:

```sh
scripts/slot.sh install-a root@<kvm-address> <release>/boot-a.img <release>/rootfs.squashfs
```

If slot B is damaged too, the console shows dm-verity errors and the device
restarts. Restore both slots from a backup with `scripts/usb-restore.sh`
(needs Loader mode, below).

### Loader mode over USB (last resort, untested)

The Rockchip boot ROM offers USB recovery (Maskrom) only when it can't load
the bootloader, which on an intact board it always can. Forcing it means
holding an eMMC line low while powering on. Where to do that on the RM1PE,
and which loader to use with `rkdeveloptool`, hasn't been worked out yet.
GL's web failsafe (U-Boot's recovery page) does not work on this board.

## GL-RMQ1

### Handled automatically

- **An update that doesn't work.** The new version is written to the spare
  slot. If it doesn't start, the start program tries it three times and then
  goes back to the version before. If it starts but fails its own check (web
  page, services and network up within 3 minutes), it goes back by itself.
  Tried on a device: about 3.5 minutes until the old version was back in the
  first case, about 4.5 in the second. The audit log says what happened
  (`update_failed`).
- **A damaged slot.** The start program checks a slot's signature before it
  starts it and passes over one that is damaged. Every block of the root
  filesystem is checked by dm-verity when it is read.
- **A power cut during the installation.** It starts over at the next start.

If the screen stays on a logo or a progress bar, wait at least 10 minutes
before you unplug the device.

### Locked out, device working

- **Forgotten web password or lost authenticator:** hold the RESET button
  (in the pinhole) for 10 seconds. After 3 seconds the screen warns that
  this deletes all settings; letting go before the 10 seconds are over
  cancels it. The Wi-Fi network is deleted too: set it up again on the
  screen, then open the address it shows within 15 minutes of the start. The
  audit log is kept.
- **Not reachable over Wi-Fi** (new router, other password): touch the
  screen, then **Wi-Fi**, and choose a network. This needs no web page.
- Over SSH with your key, `skvmd passwd` and `skvmd totp disable` work as on
  the other models.

### Back to GL's firmware

This is also the way out if the device doesn't start any more, for example
after a power cut while the start program was being replaced. It doesn't
depend on what is in the flash: the processor's own USB mode does the work.
Everything on the device is lost: Wi-Fi network, passwords, SSH keys.

**Don't write GL's recovery file as it is with `axdl-cli`.** It holds an
image for the `factory` area, where each device keeps data of its own, and
the tool writes every image in the file. The script below leaves that
area out.

You need a Linux computer with a USB port, Python 3.11 or newer, a pin for
the RESET hole, and:

- GL's 1.8.7 USB recovery file,
  `glkvm-RMQ1-nand-1.8.7-1122-1795337617.axp`, from GL's download page. Only
  this version was tried. The script checks its SHA-256.
- `axdl-cli` from [ciniml/axdl-rs](https://github.com/ciniml/axdl-rs), with
  its udev rule (its README explains both). Commit `0d4479faa484` was used.

Steps:

1. Make the file to write (the script is in `scripts/` of this repository
   and in the release folder):

   ```sh
   python3 rmq1-stock-axp.py glkvm-RMQ1-nand-1.8.7-1122-1795337617.axp stock.axp
   ```

2. Start the tool. It waits for the device:

   ```sh
   axdl-cli -f stock.axp -w
   ```

3. Unplug every cable from the KVM. Press and hold RESET **first**, then
   plug a cable from the computer into the USB-C port that normally goes to
   the managed computer. Hold RESET for about 3 seconds more, or until the
   tool starts to write. The screen stays black: that is right. If it shows
   a logo, RESET wasn't held in time: unplug and try again.
4. Writing takes about 35 seconds. When the tool is done, unplug the KVM and
   plug it in again. GL's firmware starts as on a new device.

If the tool stops halfway, repeat from step 2. This was done three times on
one GL-RMQ1, from SecureKVM installed over 1.8.7 and over 1.10.1. It wasn't
tried on a device that GL sold with a newer firmware than 1.8.7.

## Secure boot (owner's decision; not supported yet)

This is about the GL-RM1PE and GL-RM4PE; the GL-RMQ1's processor wasn't
examined for it. SecureKVM never programs fuses on any of them.


The boot ROM loads GL's bootloader without checking a signature, so
someone who can rewrite the eMMC (with the device open, or as root on it)
can replace the bootloader, kernel and root hash together. dm-verity and
signed updates don't protect against that. Rockchip secure boot closes the
gap: a hash of the owner's public key is burned into the SoC's OTP fuses,
and from then on the boot ROM runs only bootloaders signed with that key.

This is **irreversible**. A mistake, or a lost key, can leave a board that
never boots again. SecureKVM doesn't support it yet, because the
bootloader is still GL's unsigned stock one: secure boot first needs
SecureKVM to build and sign its own loader, ATF and U-Boot, and that U-Boot
to check the kernel FIT's signature. The installer will never program the
fuses, and nothing in SecureKVM does. When this is supported it will be
documented as a separate step that the owner carries out by hand.
