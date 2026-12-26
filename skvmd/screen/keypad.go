// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"image/color"
	"image/draw"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Key is a place to touch on a page, in landscape coordinates.
type Key struct {
	Label string
	Rect  image.Rectangle
}

var (
	keyBg     = color.RGBA{38, 42, 52, 255}
	keyActive = color.RGBA{92, 108, 200, 255}
)

const (
	keypadTop = 40 // the line of text above the keys
	keyW      = 80
	keyH      = (Height - keypadTop) / 2
)

// KeypadKeys lays out 1 to 5 above 6 to 0, then Del above OK, then a big
// key for something else.
func KeypadKeys(extra string) []Key {
	var keys []Key
	put := func(label string, col, row, cols int) {
		x, y := col*keyW, keypadTop+row*keyH
		keys = append(keys, Key{label, image.Rect(x, y, x+cols*keyW, y+keyH)})
	}
	for i, l := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"} {
		put(l, i%5, i/5, 1)
	}
	put("Del", 5, 0, 1)
	put("OK", 5, 1, 1)
	return append(keys, Key{extra, image.Rect(6*keyW, keypadTop, Width, Height)})
}

// RowKeys lays out big keys side by side.
func RowKeys(labels ...string) []Key {
	keys := make([]Key, len(labels))
	w := Width / len(labels)
	for i, l := range labels {
		keys[i] = Key{l, image.Rect(i*w, keypadTop, (i+1)*w, Height)}
	}
	return keys
}

// touchLow: fingers land this much below the middle of what they aim at
// (measured on the device), up to the screen's lower edge.
const touchLow = 10

// KeyAt is the label of the key a touch at p means, "" for none.
func KeyAt(keys []Key, p image.Point) string {
	p.Y -= touchLow
	for _, k := range keys {
		if p.In(k.Rect) {
			return k.Label
		}
	}
	return ""
}

// FromPanel turns a place on the panel into one on the landscape page
// (ToPanel the other way round).
func FromPanel(p image.Point) image.Point { return image.Pt(p.Y, PanelW-1-p.X) }

// Keypad draws the keys, with active highlighted, under a line of text.
func Keypad(text string, keys []Key, active string) *image.RGBA {
	drawMu.Lock()
	defer drawMu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	centred(img, line{text, 28, false, fg}, image.Rect(0, 0, Width, keypadTop))
	for _, k := range keys {
		c := keyBg
		if k.Label == active {
			c = keyActive
		}
		draw.Draw(img, k.Rect.Inset(3), image.NewUniform(c), image.Point{}, draw.Src)
		size := 40.0
		if len(k.Label) > 1 {
			size = 28
		}
		centred(img, line{k.Label, size, true, fg}, k.Rect)
	}
	return img
}

// centred draws one line in the middle of r. The caller holds drawMu.
func centred(img *image.RGBA, l line, r image.Rectangle) {
	if l.Text == "" {
		return
	}
	f, w := l.fit()
	m := f.Metrics()
	d := font.Drawer{Dst: img, Src: image.NewUniform(l.Color), Face: f,
		Dot: fixed.P(r.Min.X+(r.Dx()-w)/2, r.Min.Y+(r.Dy()+m.Ascent.Ceil()-m.Descent.Ceil())/2)}
	d.DrawString(l.Text)
}
