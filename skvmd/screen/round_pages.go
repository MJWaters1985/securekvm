// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"

	"golang.org/x/image/font"
)

// Pages of the round screen besides the Wi-Fi setup (round.go).

type roundLine struct {
	text   string
	y0, y1 int
	size   float64
	bold   bool
	c      color.RGBA
}

func roundPage(lines ...roundLine) *image.RGBA {
	drawMu.Lock()
	defer drawMu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, RoundSize, RoundSize))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	for _, l := range lines {
		if l.text != "" {
			text(img, l.text, row(l.y0, l.y1, RoundSize-40), l.size, l.bold, l.c, false)
		}
	}
	return img
}

// Home is what the round screen shows about the network.
type Home struct {
	Network string // "" if not connected
	Address string
	Setup   bool // no network is saved
	Remote  int  // how many people watch and control the computer from afar
}

// RoundHome is the normal page: the time (or the name, before the clock is
// set), and how to reach the device.
func RoundHome(clock, date string, h Home) *image.RGBA {
	if clock == "" {
		clock = "SecureKVM"
	}
	name, addr, c := shown(h.Network), h.Address, fg
	switch {
	case h.Network == "" && h.Setup:
		name, addr, c = "No Wi-Fi", "Touch to set it up", warn
	case h.Network == "":
		name, addr, c = "Not connected", "Touch for settings", warn
	case addr == "":
		addr = "Waiting for an address"
	}
	img := roundPage(roundLine{date, 62, 92, bodySize, false, subtle},
		roundLine{clock, 96, 180, 72, true, fg},
		roundLine{name, 204, 236, titleSize, true, c},
		roundLine{addr, 240, 270, bodySize, false, subtle})
	if h.Remote > 0 {
		s := "Remote Session"
		if h.Remote > 1 {
			s = fmt.Sprintf("%d Remote Sessions", h.Remote)
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		r := row(280, 312, 196)
		pill(img, r, warn)
		text(img, s, r.Inset(4), bodySize, true, bg, false)
	}
	return img
}

// RoundMessage is a short message with a smaller text below it.
func RoundMessage(title, sub string) *image.RGBA {
	img := roundPage(roundLine{title, 100, 150, headingSize, true, fg})
	paragraph(img, sub, 160, 4, bodySize, fg)
	return img
}

// Labels of the confirmation page's keys.
const (
	RoundYes = "Confirm"
	RoundNo  = "Cancel"
)

// RoundConfirmKeys are the places to touch on RoundConfirm.
func RoundConfirmKeys() []Key { return bottom(RoundNo, RoundYes) }

// RoundHit is the label of the key at p, "" for none.
func RoundHit(keys []Key, p image.Point) string { return hit(keys, p) }

// RoundConfirm asks the owner to confirm a change.
func RoundConfirm(summary string) *image.RGBA {
	img := roundPage(roundLine{"Confirm?", titleTop, titleEnd, titleSize, true, fg})
	paragraph(img, summary, 72, 7, 18, fg) // smaller: a key's fingerprint is long
	drawKeys(img, RoundConfirmKeys(), RoundYes)
	return img
}

// drawKeys draws keys, the one labelled active in the accent colour.
func drawKeys(img *image.RGBA, keys []Key, active string) {
	drawMu.Lock()
	defer drawMu.Unlock()
	for _, k := range keys {
		drawKey(img, k, k.Label == active)
	}
}

// Labels of the settings menu's keys.
const (
	MenuWifi     = "Wi-Fi"
	MenuRotation = "Rotation"
	MenuTimeout  = "Screen timeout"
	MenuAbout    = "About"
	MenuClose    = "Close"
)

// RoundMenuKeys are the places to touch on RoundMenu.
func RoundMenuKeys() []Key {
	return append([]Key{{MenuWifi, slot(0)}, {MenuRotation, slot(1)}, {MenuTimeout, slot(2)},
		{MenuAbout, slot(3)}}, bottom(MenuClose)...)
}

// RoundMenu is the settings menu.
func RoundMenu() *image.RGBA {
	img := roundPage(roundLine{"Settings", titleTop, titleEnd, titleSize, true, fg})
	keys := RoundMenuKeys()
	rows := len(keys) - 1
	drawKeys(img, keys[rows:], "")
	drawMu.Lock()
	defer drawMu.Unlock()
	for _, k := range keys[:rows] {
		drawRow(img, k.Label, k.Rect, 0, fg, false)
	}
	return img
}

// Labels of the keys on the pages that change a value.
const (
	TurnLeft  = "Turn left"
	TurnRight = "Turn right"
	Shorter   = "Shorter"
	Longer    = "Longer"
	ValueDone = "Done"
)

func valueKeys(less, more string) []Key {
	return append(side(row(144, 212, rowW), less, more), bottom(ValueDone)...)
}

// valuePage shows a setting's value; note, if any, says what went wrong.
func valuePage(title, value, note string, keys []Key) *image.RGBA {
	l := roundLine{value, 86, 136, headingSize, true, fg}
	if note != "" {
		l = roundLine{note, 86, 136, bodySize, false, warn}
	}
	img := roundPage(roundLine{title, titleTop, titleEnd, titleSize, true, fg}, l)
	drawKeys(img, keys, ValueDone)
	return img
}

// RoundRotationKeys are the places to touch on RoundRotation.
func RoundRotationKeys() []Key { return valueKeys(TurnLeft, TurnRight) }

// RoundRotation is the page that turns the picture, and turns with it.
func RoundRotation(rotation int, note string) *image.RGBA {
	return valuePage(MenuRotation, fmt.Sprintf("%d°", rotation), note, RoundRotationKeys())
}

// RoundTimeoutKeys are the places to touch on RoundTimeout.
func RoundTimeoutKeys() []Key { return valueKeys(Shorter, Longer) }

// RoundTimeout is the page for when the screen turns off by itself; value is
// in words.
func RoundTimeout(value, note string) *image.RGBA {
	return valuePage(MenuTimeout, value, note, RoundTimeoutKeys())
}

// RoundAboutKeys are the places to touch on RoundAbout.
func RoundAboutKeys() []Key { return bottom(ValueDone) }

// RoundAbout says what this firmware is. The details, with every
// component's license, are too long for this screen.
func RoundAbout(version, copyright, license string) *image.RGBA {
	img := roundPage(roundLine{MenuAbout, titleTop, titleEnd, titleSize, true, fg},
		roundLine{"SecureKVM " + version, 72, 104, titleSize, true, fg},
		roundLine{copyright, 108, 134, bodySize, false, fg},
		roundLine{license, 134, 160, bodySize, false, fg},
		roundLine{"Full details: web console,", 176, 202, bodySize, false, subtle},
		roundLine{"Settings → About", 202, 228, bodySize, false, subtle})
	drawKeys(img, RoundAboutKeys(), ValueDone)
	return img
}

// paragraph wraps s over up to max rows from y down, breaking at spaces
// where it can: a key's fingerprint has none, and must be shown whole.
func paragraph(img *image.RGBA, s string, y, max int, size float64, c color.RGBA) {
	rs := []rune(shown(s))
	drawMu.Lock()
	defer drawMu.Unlock()
	f := face(false, size)
	h := int(size) + 5
	for i := 0; i < max && len(rs) > 0; i++ {
		r := row(y+i*h, y+(i+1)*h, RoundSize-24)
		n := len(rs)
		for n > 1 && font.MeasureString(f, string(rs[:n])).Ceil() > r.Dx() {
			n--
		}
		if n < len(rs) && i < max-1 {
			for j := n; j > n/2; j-- {
				if rs[j] == ' ' {
					n = j
					break
				}
			}
		} else if n < len(rs) {
			n = len(rs) // the last row: cut with "…"
		}
		// drawn as is: text would shrink a line that fits
		text(img, string(rs[:n]), r, size, false, c, false)
		rs = rs[n:]
		for len(rs) > 0 && rs[0] == ' ' {
			rs = rs[1:]
		}
	}
}
