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
	case "rm1":
		return "gpio3:0", "gpio2:31,30"
	case "rm1pe":
		return "gpio5:28", "gpio5:26,27"
	case "rm4pe":
		return "gpio5:28", ""
	}
	return "", ""
}
