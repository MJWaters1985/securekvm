// SPDX-License-Identifier: GPL-2.0-only

package settings

// The status LED is on (white once securekvm is ready) unless
// /data/led-off exists. It is blue while booting either way: the boot
// loader sets that before securekvm runs.
var ledOffFlag = "/data/led-off"

// LEDEnabled reports whether the status LED lights once ready.
func LEDEnabled() bool { return !exists(ledOffFlag) }

// SetLED turns the status LED on or off.
func SetLED(on bool) error { return setFlag(ledOffFlag, !on) }
