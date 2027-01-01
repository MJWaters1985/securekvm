// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestKeypad(t *testing.T) {
	keys := KeypadKeys(InOrder, "Close")
	page := image.Rect(0, 0, Width, Height)
	for i, k := range keys {
		if !k.Rect.In(page) {
			t.Errorf("%s: %v is outside the page", k.Label, k.Rect)
		}
		for _, o := range keys[:i] {
			if k.Rect.Overlaps(o.Rect) {
				t.Errorf("%s overlaps %s", k.Label, o.Label)
			}
		}
		mid := k.Rect.Min.Add(k.Rect.Size().Div(2))
		for _, p := range []image.Point{mid, mid.Add(image.Pt(0, keyH/2))} {
			if got := KeyAt(keys, p); got != k.Label {
				t.Errorf("at %v: %q, want %q", p, got, k.Label)
			}
		}
	}
	if got := KeyAt(keys, image.Pt(100, 10)); got != "" {
		t.Errorf("above the keys: %q", got)
	}
	if dir := os.Getenv("SKVM_SCREEN_DUMP"); dir != "" {
		for name, img := range map[string]*image.RGBA{
			"keypad": Keypad("● ● ● ●", keys, "4"),
			"wait":   Waiting("Too many wrong PINs. Try again in", "14:59", SideKey("Close")),
			"change": Keypad("Change the PIN: type the current PIN", KeypadKeys(InOrder, "Cancel"), ""),
			"reset":  Warning("Deletes all settings in 12 s", "Let go of the button to cancel."),
			"menu":   Keypad("Unlocked. Locks after 15 min without a touch.", RowKeys("Lock now", "Close"), ""),
			"locked": ConfirmLocked("turn SSH on"),
		} {
			f, _ := os.Create(filepath.Join(dir, name+".png"))
			png.Encode(f, img)
			f.Close()
		}
	}
}

func TestFromPanel(t *testing.T) {
	// Where a page's pixel lands on the panel leads back to that pixel.
	src := image.NewRGBA(image.Rect(0, 0, Width, Height))
	at := image.Pt(123, 45)
	src.SetRGBA(at.X, at.Y, fg)
	dst := ToPanel(src)
	for y := range PanelH {
		for x := range PanelW {
			if dst.RGBAAt(x, y) == fg {
				if got := FromPanel(image.Pt(x, y)); got != at {
					t.Errorf("%v, want %v", got, at)
				}
				return
			}
		}
	}
	t.Error("pixel lost")
}

// The display's loop and the PIN lock draw at the same time (go test -race).
func TestDrawTogether(t *testing.T) {
	want := Keypad("Type the PIN", KeypadKeys(InOrder, "Close"), "1")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 20 {
				Clock("14:05:09", "Monday")
				Message("Locking in 30 s", "Touch the screen.")
			}
		}()
		go func() {
			defer wg.Done()
			for range 20 {
				if got := Keypad("Type the PIN", KeypadKeys(InOrder, "Close"), "1"); !bytes.Equal(got.Pix, want.Pix) {
					t.Error("a garbled keypad")
					return
				}
			}
		}()
	}
	wg.Wait()
}

// Each digit lands on each place about equally often.
func TestScramble(t *testing.T) {
	const rounds = 5000
	var n [10][10]int
	for range rounds {
		o := Scrambled()
		if len(o) != 10 {
			t.Fatalf("order %q", o)
		}
		for i := range 10 {
			n[o[i]-'0'][i]++
		}
	}
	for d := range n {
		sum := 0
		for i, c := range n[d] {
			if sum += c; c < rounds/10*7/10 || c > rounds/10*13/10 {
				t.Errorf("digit %d on place %d: %d times", d, i, c)
			}
		}
		if sum != rounds { // missing from an order, or in it twice
			t.Errorf("digit %d: %d times in %d orders", d, sum, rounds)
		}
	}
}
