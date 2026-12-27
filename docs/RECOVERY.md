# Recovery

What to do when a SecureKVM device doesn't come up as it should, from the
cases it handles by itself to the ones that need a serial console.
Installing and using SecureKVM doesn't need a serial console; only the
"Slot A doesn't start" case below does. Steps
marked **untested** have not been carried out on an RM1PE yet; read the
whole section before starting one. The RM4PE has the same partition layout
and slots, so the same steps apply; its automatic update path has run, but
none of the manual steps has been tried on one yet. The RM1 has
the same slots and a smaller `rootfs` partition (256 MiB).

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
  the device for 10 seconds (the RM1PE's LED blinks and the RM4PE's screen
  says so while it counts). This deletes every
  setting, including the network settings, and restarts into first-run
  setup, which stays open for 15 minutes. Virtual-media images and the
  audit log are kept.
- **Forgotten PIN (GL-RM4PE's PIN lock):** the same 10-second hold, which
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

## Secure boot (owner's decision; not supported yet)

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
