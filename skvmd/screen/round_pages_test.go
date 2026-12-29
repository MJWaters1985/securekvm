// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundPages(t *testing.T) {
	fp := "add SSH key SHA256:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/AbCdE (someone@a-computer-with-a-long-name)"
	pages := map[string]*image.RGBA{
		"starting":  RoundProgress(Starting(BootWifi)),
		"install":   RoundProgress(Progress{"Installing", "Writing slot B", "Keep it plugged in", 63}),
		"update":    RoundProgress(Progress{"Updating", "Writing the new version", "Keep it plugged in", 8}),
		"restart":   RoundProgress(Progress{"Updating", "Restarting…", "Keep it plugged in", 100}),
		"refused":   RoundMessage("Not installed", "The new firmware was refused. The old one starts again."),
		"cantstart": RoundMessage("Can't start", "Neither firmware slot works. Trying again."),
		"home":      RoundHome("14:05", "Friday, 4 December 2026", Home{Network: "Home", Address: "192.168.100.200"}),
		"session":   RoundHome("14:05", "Friday, 4 December 2026", Home{Network: "Home", Address: "192.168.100.200", Remote: 1}),
		"sessions":  RoundHome("", "", Home{Network: "Home", Address: "192.168.100.200", Remote: 4}),
		"noclock":   RoundHome("", "", Home{Network: "Home"}),
		"setup":     RoundHome("", "", Home{Setup: true}),
		"offline":   RoundHome("2:05:09 PM", "2026-12-04", Home{}),
		"message":   RoundMessage("Let go to cancel", "Holding for 10 seconds deletes all settings."),
		"menu":      RoundMenu(),
		"rotation":  RoundRotation(270, ""),
		"turnfail":  RoundRotation(0, "The setting was not saved"),
		"timeout":   RoundTimeout("30 seconds", ""),
		"about":     RoundAbout("0.3.0", "Copyright © 2026 Mike Waters", "GPL-2.0-only, no warranty"),
		"confirm":   RoundConfirm(fp),
		"confirm3x": RoundConfirm(fp + ", " + fp + ", " + fp),
	}
	for name, img := range pages {
		if img.Bounds() != image.Rect(0, 0, RoundSize, RoundSize) {
			t.Errorf("%s: %v", name, img.Bounds())
		}
	outside:
		for y := range RoundSize {
			for x := range RoundSize {
				if img.RGBAAt(x, y) != bg && !inCircle(image.Pt(x, y)) {
					t.Errorf("%s: drawn outside the circle at %d,%d", name, x, y)
					break outside
				}
			}
		}
		if dir := os.Getenv("SKVM_SCREEN_DUMP"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "round-p-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
	for _, keys := range [][]Key{RoundMenuKeys(), RoundRotationKeys(), RoundTimeoutKeys(), RoundAboutKeys()} {
		for i, k := range keys {
			for _, o := range keys[:i] {
				if k.Rect.Overlaps(o.Rect) {
					t.Errorf("%q overlaps %q", k.Label, o.Label)
				}
			}
			if k.Rect.Dx() < 100 || k.Rect.Dy() < 40 {
				t.Errorf("key %q is too small: %v", k.Label, k.Rect.Size())
			}
		}
	}
	for _, k := range append(append(RoundConfirmKeys(), RoundMenuKeys()...), RoundRotationKeys()...) {
		for _, p := range []image.Point{k.Rect.Min, k.Rect.Max, {X: k.Rect.Min.X, Y: k.Rect.Max.Y}, {X: k.Rect.Max.X, Y: k.Rect.Min.Y}} {
			if !inCircle(p) {
				t.Errorf("key %q is off the screen", k.Label)
			}
		}
	}
}
