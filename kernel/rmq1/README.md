# The GL-RMQ1's kernel

Linux 6.18.71 (long-term support) from kernel.org, checked against the SHA-256
in `sources.lock`. `scripts/kernel-rmq1.sh` unpacks it, applies `patches/` and
copies in our driver and device trees. The RM1PE and RM4PE use a different
kernel (Rockchip's); nothing here affects them.

| File | What |
|---|---|
| `config` | the drivers and features the device needs |
| `hardening.config` | the shared hardening, for 32-bit ARM |
| `start.config` | the start program's small kernel (`skvmd/cmd/starter`) |
| `dts/` | device trees: the firmware's and the start program's |
| `drivers/gsv1127x.c` | the video bridge between the computer's USB-C port and the processor |

## Patches

| Patch | From |
|---|---|
| 0001 platform | [onekvm/linux-6.18-ax620e](https://github.com/onekvm/linux-6.18-ax620e) `211d954d271a`: clocks, pins, resets, watchdog, USB, touch and temperature drivers for the chip; other boards' parts left out |
| 0002 capture and encoder | [onekvm/osdrv-ax620e](https://github.com/onekvm/osdrv-ax620e) `d7721b0dfd27`, unchanged; scaler, JPEG encoder and NPU left out |
| 0003 Wi-Fi | AICSemi's driver as sent to linux-wireless, version 6 (17 December 2026), unchanged |
| 0004–0013 | SecureKVM's own changes |
| 0014 sound | onekvm/linux-6.18-ax620e `211d954d271a`: the audio input and its DMA, unchanged; the speaker part left out |
| 0015, 0016 | SecureKVM's own changes |

All of it is under the GPL, version 2 (some files MIT or GPL at the user's
choice); the notices are in the files. Our own changes:

- **0004** clears interrupts the previous kernel left enabled, which stopped the start.
- **0005** sets the Wi-Fi chip's pins to the voltage the board runs them at.
- **0006** lets the receiver start and stop the bridge, in the order it needs to lock.
- **0007** makes the Wi-Fi driver build on 6.18 and checks lengths the chip sends.
- **0008** fixes a race in the USB driver that could lose a virtual drive's
  answer, after which the computer resets keyboard, mouse and drive.
- **0009** lets a virtual CD be bigger than 2.2 GB.
- **0010** limits the screen light's duty cycle to what the panel is made for.
- **0011** adds our bridge driver to the build.
- **0012** starts the Wi-Fi driver once its firmware can be read.
- **0013** removes the encoder's own device file, which hands out physical
  memory addresses; programs use the standard video interface.
- **0015** lets the device tree choose the audio input's lane; this board
  uses another one than the board the driver was written for.
- **0016** clears a stop left over from the previous capture, which kept the first
  one after a change of display mode from getting any picture.
