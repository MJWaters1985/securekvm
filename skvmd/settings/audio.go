// SPDX-License-Identifier: GPL-2.0-only

package settings

// HDMI audio is on unless /data/hdmi-audio-off exists.
var audioOffFlag = "/data/hdmi-audio-off"

// AudioEnabled reports whether HDMI audio is passed to viewers.
func AudioEnabled() bool { return !exists(audioOffFlag) }

// SetAudio turns HDMI audio on or off (takes effect within a second).
func SetAudio(on bool) error { return setFlag(audioOffFlag, !on) }
