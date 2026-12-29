// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"encoding/hex"
	"image"
	"testing"
	"time"
)

func TestBar(t *testing.T) {
	var b Bar
	t0 := time.Unix(1000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	b.step(20, 10*time.Second, t0)
	for ms, want := range map[int]int{-500: 0, 0: 0, 5000: 10, 9999: 19, 10000: 20, 60000: 20} {
		if got := b.at(at(ms)); got != want {
			t.Errorf("at %d ms: %d, want %d", ms, got, want)
		}
	}
	b.step(60, 4*time.Second, at(5000)) // done early: goes on from where it is
	if got := b.at(at(5000)); got != 10 {
		t.Errorf("the next step begins at %d", got)
	}
	if got := b.at(at(7000)); got != 35 {
		t.Errorf("halfway through the next step: %d", got)
	}
	b.step(30, 0, at(7000)) // never back
	if got := b.at(at(7000)); got != 35 {
		t.Errorf("went back to %d", got)
	}
	b.step(100, 0, at(7000))
	if got := b.at(at(7000)); got != 100 {
		t.Errorf("set to 100, is %d", got)
	}
}

// The filled part is as long as it should be, in the warnings' orange.
func TestRoundProgress(t *testing.T) {
	y := (progressBar.Min.Y + progressBar.Max.Y) / 2
	for pct, want := range map[int]int{-5: 0, 0: 0, 1: 16, 50: 120, 99: 237, 100: 240, 140: 240} {
		img := RoundProgress(Progress{"Installing", "Writing", "Keep it plugged in", pct})
		n := 0
		for x := range RoundSize {
			if img.RGBAAt(x, y) == warn {
				n++
			}
		}
		if n != want {
			t.Errorf("%d%%: %d pixels filled, want %d", pct, n, want)
		}
		if p := image.Pt(progressBar.Max.X-9, y); pct < 90 && img.RGBAAt(p.X, p.Y) != keyBg {
			t.Errorf("%d%%: no track", pct)
		}
	}
}

func TestBootLogo(t *testing.T) {
	// The header of the logo the bootloader is known to show.
	const header = "424df6ee050000000000360000002800000068010000680100000100180000000000c0ee0500c40e0000c40e00000000000000000000"
	for _, rot := range []int{0, 90, 180, 270} {
		b := BootLogo(rot)
		if got := hex.EncodeToString(b[:54]); got != header || len(b) != 388854 {
			t.Fatalf("%d bytes, header %s", len(b), got)
		}
		page := RoundToPanel(RoundProgress(Starting(0)), rot)
		for y := range RoundSize {
			for x := range RoundSize {
				o, c := 54+(y*RoundSize+x)*3, page.RGBAAt(x, y)
				if b[o] != c.B || b[o+1] != c.G || b[o+2] != c.R {
					t.Fatalf("rotation %d: %d,%d differs from the start-up page", rot, x, y)
				}
			}
		}
	}
}
