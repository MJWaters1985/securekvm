// SPDX-License-Identifier: GPL-2.0-only

package settings

// BoardGPIO returns the reset button and status LED GPIO specs (see
// packages button and led) for a board, "" where the board has none. An
// unknown board gets neither, so privd never drives lines it doesn't know.
// The RM4PE has the RM1PE's reset button but no LED on its lines: GL's own
// LED service starts only on the RM1 models, as those pins "may conflict
// with pins on other products".
func BoardGPIO(board string) (button, led string) {
	switch board {
	case "rm1pe":
		return "gpio5:28", "gpio5:26,27"
	case "rm4pe":
		return "gpio5:28", ""
	case "rmq1":
		return "6001000.gpio:2", "" // its screen shows what an LED would; the chip has no name of its own
	}
	return "", ""
}

// BoardHasWifi: the GL-RMQ1 has Wi-Fi in place of Ethernet, and a round
// touch screen to set it up.
func BoardHasWifi(board string) bool { return board == "rmq1" }

// BoardDisplayPort reports whether the computer's picture arrives over
// DisplayPort (USB-C) instead of HDMI.
func BoardDisplayPort(board string) bool { return board == "rmq1" }

// BoardStreamsMedia: virtual media images stay in the browser; the device has
// no storage for them.
func BoardStreamsMedia(board string) bool { return board == "rmq1" }

// BoardIface is the network interface of a board (S40network: the same).
func BoardIface(board string) string {
	if BoardHasWifi(board) {
		return "wlan0"
	}
	return "eth0"
}
