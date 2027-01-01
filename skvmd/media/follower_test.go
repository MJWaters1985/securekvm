// SPDX-License-Identifier: GPL-2.0-only

package media

import "testing"

func TestMode(t *testing.T) {
	hd := Mode{1920, 1080, 60000}
	for _, c := range []struct {
		m    Mode
		fps  int
		text string
		same bool // as hd
	}{
		{hd, 60, "1920×1080 at 60 Hz", true},
		{Mode{1920, 1080, 59940}, 60, "1920×1080 at 59.94 Hz", true},
		{Mode{1920, 1080, 50000}, 50, "1920×1080 at 50 Hz", false},
		{Mode{3840, 2160, 30000}, 30, "3840×2160 at 30 Hz", false},
		{Mode{640, 480, 100}, 1, "640×480 at 0.10 Hz", false},
	} {
		if c.m.FPS() != c.fps || c.m.String() != c.text || c.m.Same(hd) != c.same {
			t.Errorf("%+v: %d, %q, same %t", c.m, c.m.FPS(), c.m.String(), c.m.Same(hd))
		}
	}
}

func TestBitrate(t *testing.T) {
	const base = 8_000_000
	for _, c := range []struct {
		m    Mode
		want int
	}{
		{Mode{1920, 1080, 60000}, base},
		{Mode{1920, 1080, 30000}, base / 2},
		{Mode{640, 480, 60000}, base / 4},   // at least a quarter
		{Mode{3840, 2160, 60000}, base * 2}, // at most twice
		{Mode{3840, 2160, 30000}, base * 2}, // exactly twice
	} {
		if got := Bitrate(base, c.m); got != c.want {
			t.Errorf("%s: %d, want %d", c.m, got, c.want)
		}
	}
}
