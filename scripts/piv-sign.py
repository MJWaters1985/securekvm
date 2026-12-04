#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
# /// script
# requires-python = ">=3.9"
# dependencies = ["yubikey-manager==5.9.2"]
# ///
#
# Signs stdin with the YubiKey's PIV slot 9c key (ECDSA P-384, SHA-384) and
# prints the DER signature: the SIGN_CMD for scripts/make-bundle.sh.
#
#   SIGN_CMD='uv run --script scripts/piv-sign.py' scripts/make-bundle.sh - signer.pem
#
# Asks for the PIN on the terminal, then waits for a touch. With more than
# one YubiKey plugged in, YUBIKEY_SERIAL picks one.
import getpass
import os
import sys

from cryptography.hazmat.primitives import hashes
from ykman.device import list_all_devices
from yubikit.core.smartcard import SmartCardConnection
from yubikit.piv import KEY_TYPE, SLOT, InvalidPinError, PivSession


def die(msg):
    print(f"piv-sign: {msg}", file=sys.stderr)
    sys.exit(1)


def main():
    data = sys.stdin.buffer.read()
    want = os.environ.get("YUBIKEY_SERIAL")
    devs = [(d, i) for d, i in list_all_devices([SmartCardConnection]) if not want or str(i.serial) == want]
    if not devs:
        die("no YubiKey found" + (f" with serial {want}" if want else ""))
    if len(devs) > 1:
        die("more than one YubiKey; set YUBIKEY_SERIAL")
    dev, info = devs[0]
    with dev.open_connection(SmartCardConnection) as conn:
        piv = PivSession(conn)
        meta = piv.get_slot_metadata(SLOT.SIGNATURE)
        if meta.key_type != KEY_TYPE.ECCP384:
            die(f"slot 9c holds {meta.key_type.name}, not ECCP384")
        pin = getpass.getpass(f"PIN for YubiKey {info.serial}: ")
        try:
            piv.verify_pin(pin)
        except InvalidPinError as e:
            die(f"wrong PIN ({e.attempts_remaining} tries left)")
        print("Touch the YubiKey…", file=sys.stderr, flush=True)
        sig = piv.sign(SLOT.SIGNATURE, KEY_TYPE.ECCP384, data, hashes.SHA384())
    sys.stdout.buffer.write(sig)


if __name__ == "__main__":
    main()
