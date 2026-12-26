// SPDX-License-Identifier: GPL-2.0-only

package settings

// The GL-RM4PE's front button changes the managed computer unless
// /data/button-switch-off exists. Its other uses (confirming a change, a
// settings reset) don't depend on this.
var buttonSwitchOffFlag = "/data/button-switch-off"

// ButtonSwitch reports whether a tap on the front button changes computers.
func ButtonSwitch() bool { return !exists(buttonSwitchOffFlag) }

// SetButtonSwitch turns that on or off.
func SetButtonSwitch(on bool) error { return setFlag(buttonSwitchOffFlag, !on) }
