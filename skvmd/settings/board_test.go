// SPDX-License-Identifier: GPL-2.0-only

package settings

import "testing"

func TestBoardGPIO(t *testing.T) {
	for _, c := range []struct{ board, button, led string }{
		{"rm1", "gpio3:0", "gpio2:31,30"},
		{"rm1pe", "gpio5:28", "gpio5:26,27"},
		{"rm4pe", "gpio5:28", ""},
		{"", "", ""},
		{"rmq1", "", ""},
	} {
		if b, l := BoardGPIO(c.board); b != c.button || l != c.led {
			t.Errorf("%q: %q, %q; want %q, %q", c.board, b, l, c.button, c.led)
		}
	}
}
