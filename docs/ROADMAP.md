# Roadmap

What is planned for the next version, and what may come after it. These are
plans, not promises: there are no dates, and things can change or drop out
when testing shows a problem. What each release really contains is in the
[release notes](RELEASE-NOTES.md).

## 0.3.0

### All models

- **Wake-on-LAN.** Turn on a sleeping or switched-off computer from the
  viewer. You enter the computer's network (MAC) address in the settings;
  without one the feature is off. The KVM only sends to the addresses you
  entered, only on its own network, and notes each wake in the audit log. The
  computer has to support it: on the GL-RMQ1, which has Wi-Fi only, it also
  depends on your access point passing the packet on.
- **Faster, steadier changes of picture.** We will look at how the KVM handles
  a change of resolution or display mode, and improve its speed and
  stability where testing shows it helps.

### GL-RM1PE and GL-RM4PE

- **Disk images streamed from the browser**, as on the GL-RMQ1: choose an
  `.iso` on your computer and the managed computer can start from it, without
  copying it to the KVM first. Uploading images stays possible.

### GL-RMQ1

- **PIN lock for the touch screen**, like the GL-RM4PE's. It keeps people
  near the device from changing its Wi-Fi network or confirming a change that
  is waiting. Holding the reset button still resets the settings.

## Later

Wanted, but not assigned to a version:

- A newer Linux kernel for the GL-RM1PE and GL-RM4PE. They use 6.1, which gets
  fixes until December 2027.
- Sound at rates other than 48 kHz on the GL-RMQ1.

## Not planned for now

- **Power and reset buttons (ATX).** This needs an extra board for each
  computer.
- **Cloud access.** SecureKVM doesn't connect to a vendor's servers. For access
  from outside, use a VPN on your own network.

## Ideas and problems

Open an [issue](https://github.com/MJWaters1985/securekvm/issues). Please
report security problems privately, as [SECURITY.md](../SECURITY.md) describes.
