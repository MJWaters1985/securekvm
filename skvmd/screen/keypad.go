// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"crypto/rand"
	"image"
	"image/color"
	"image/draw"
	"math/big"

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
	keypadTop = 40  // the line of text above the keys
	keyW      = 80  // a digit
	editW     = 136 // Del and OK
	editX     = 5 * keyW
	sideX     = editX + editW
	keyH      = (Height - keypadTop) / 2
)

// InOrder is the usual order of the digits, read along the rows.
const InOrder = "1234567890"

// Scrambled is a random order. Someone who sees where a finger goes, or the
// marks it leaves, doesn't learn the PIN from that.
func Scrambled() string {
	d := []byte(InOrder)
	for i := len(d) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			panic(err) // crypto/rand never fails
		}
		j := int(n.Int64())
		d[i], d[j] = d[j], d[i]
	}
	return string(d)
}

// KeypadKeys lays out the ten digits in the given order, five above five,
// then Del above OK, then a key for something else.
func KeypadKeys(order, extra string) []Key {
	var keys []Key
	put := func(label string, x, w, row int) {
		y := keypadTop + row*keyH
		keys = append(keys, Key{label, image.Rect(x, y, x+w, y+keyH)})
	}
	for i, d := range order {
		put(string(d), i%5*keyW, keyW, i/5)
	}
	put("Del", editX, editW, 0)
	put("OK", editX, editW, 1)
	return append(keys, SideKey(extra))
}

// SideKey is the key at the right edge.
func SideKey(label string) Key { return Key{label, image.Rect(sideX, keypadTop, Width, Height)} }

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
			size = 26
		}
		centred(img, line{k.Label, size, true, fg}, k.Rect)
	}
	return img
}

// Waiting is the keypad without its digits while no PIN is taken: a line of
// text, the time left, and the key at the side.
func Waiting(text, left string, side Key) *image.RGBA {
	img := Keypad(text, []Key{side}, "")
	drawMu.Lock()
	defer drawMu.Unlock()
	centred(img, line{left, 80, true, fg}, image.Rect(0, keypadTop, side.Rect.Min.X, Height))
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
