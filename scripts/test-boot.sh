#!/bin/sh
# Boot SecureKVM once from the 'recovery' partition, from a running stock system
# (needs stock's python3). On SecureKVM itself: skvmd boot-test-slot.
#   scripts/test-boot.sh root@<kvm-host>
# Sets the Rockchip reboot reason to "recovery" (kernel reboot syscall with
# LINUX_REBOOT_CMD_RESTART2), which the stock U-Boot honours for one boot.
# The reason lives in the PMU syscon and is lost on power-off, so a power
# cycle always returns to the stock firmware on 'boot'.
set -eu
[ $# -eq 1 ] || { echo "usage: $0 root@<kvm-host>" >&2; exit 2; }
ssh -o BatchMode=yes -o ForwardAgent=no "$1" '
    sync
    nohup python3 -I -c "
import ctypes, os, time
os.sync(); time.sleep(1)
libc = ctypes.CDLL(None, use_errno=True)
nr = 142 if os.uname().machine == \"aarch64\" else 88  # reboot(2) on 64- and 32-bit ARM
libc.syscall(nr, ctypes.c_ulong(0xfee1dead), ctypes.c_ulong(672274793), ctypes.c_ulong(0xA1B2C3D4), ctypes.c_char_p(b\"recovery\"))
" >/dev/null 2>&1 &'
echo "rebooting into SecureKVM (one shot). Power-cycle to return to stock."
