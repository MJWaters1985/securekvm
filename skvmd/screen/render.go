// SPDX-License-Identifier: GPL-2.0-only

// Package screen draws the RM4PE's front display: a 172×640 DSI panel
// mounted as a 640×172 landscape strip. Pages are drawn in landscape and
// turned a quarter clockwise into the panel's portrait buffer.
package screen

import (
	"image"
	"image/color"
	"image/draw"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Landscape size of a page; the panel is PanelW×PanelH (portrait).
const (
	Width   = 640
	Height  = 172
	PanelW  = Height
	PanelH  = Width
	marginX = 24
)

var (
	bg     = color.RGBA{0, 0, 0, 255}
	fg     = color.RGBA{255, 255, 255, 255}
	subtle = color.RGBA{160, 168, 182, 255}
)

var (
	fontsOnce       sync.Once
	medium, regular *opentype.Font
	faceMu          sync.Mutex
	faces           = map[faceKey]font.Face{}

	// drawMu: a font.Face can't be used by two goroutines at once, and the
	// display's own loop and the PIN lock both draw pages.
	drawMu sync.Mutex
)

type faceKey struct {
	bold bool
	size float64
}

func face(bold bool, size float64) font.Face {
	fontsOnce.Do(func() {
		medium, _ = opentype.Parse(gomedium.TTF)
		regular, _ = opentype.Parse(goregular.TTF)
	})
	faceMu.Lock()
	defer faceMu.Unlock()
	k := faceKey{bold, size}
	if f, ok := faces[k]; ok {
		return f
	}
	src := regular
	if bold {
		src = medium
	}
	f, err := opentype.NewFace(src, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err) // the embedded fonts always parse
	}
	faces[k] = f
	return f
}

// CanShow reports whether the display's font has every character of s, and
// the first one it lacks.
func CanShow(s string) (rune, bool) {
	face(true, 56) // loads the fonts
	var buf sfnt.Buffer
	for _, r := range s {
		if i, err := medium.GlyphIndex(&buf, r); err != nil || i == 0 {
			return r, false
		}
	}
	return 0, true
}

// line is one line of text: the largest size up to Size that fits the width.
type line struct {
	Text  string
	Size  float64
	Bold  bool
	Color color.RGBA
}

func (l line) fit() (font.Face, int) {
	for size := l.Size; ; size -= 2 {
		f := face(l.Bold, size)
		w := font.MeasureString(f, l.Text).Ceil()
		if w <= Width-2*marginX || size <= 10 {
			return f, w
		}
	}
}

// page draws lines centred, as a block, on a black landscape page.
func page(lines ...line) *image.RGBA {
	drawMu.Lock()
	defer drawMu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	type placed struct {
		f      font.Face
		w      int
		ascent int
		height int
		l      line
	}
	var ps []placed
	total := 0
	const gap = 6
	for _, l := range lines {
		if l.Text == "" {
			continue
		}
		f, w := l.fit()
		m := f.Metrics()
		p := placed{f: f, w: w, ascent: m.Ascent.Ceil(), height: m.Ascent.Ceil() + m.Descent.Ceil(), l: l}
		if len(ps) > 0 {
			total += gap
		}
		total += p.height
		ps = append(ps, p)
	}
	y := (Height - total) / 2
	for _, p := range ps {
		d := font.Drawer{Dst: img, Src: image.NewUniform(p.l.Color), Face: p.f,
			Dot: fixed.P((Width-p.w)/2, y+p.ascent)}
		d.DrawString(p.l.Text)
		y += p.height + gap
	}
	return img
}

// Splash is the boot screen: "SecureKVM" and a status line below it.
func Splash(status string) *image.RGBA {
	return page(line{"SecureKVM", 72, true, fg}, line{status, 26, false, subtle})
}

// Clock is the time with the date below it (no date if date is "").
func Clock(clock, date string) *image.RGBA {
	size := 96.0
	if date == "" {
		size = 112
	}
	return page(line{clock, size, true, fg}, line{date, 30, false, subtle})
}

// Message is a short message with a smaller line below it.
func Message(title, sub string) *image.RGBA {
	return page(line{title, 56, true, fg}, line{sub, 28, false, subtle})
}

// Confirm asks the owner to hold the front button to confirm a change, and
// says which change (privd's confirmer).
func Confirm(summary string) *image.RGBA {
	return page(line{"Hold the button 3 s to confirm:", 40, true, fg}, line{summary, 28, false, fg})
}

// ConfirmLocked is Confirm while the device is locked (skvmd/pinlock).
func ConfirmLocked(summary string) *image.RGBA {
	return page(line{"Touch to unlock, then confirm:", 40, true, fg}, line{summary, 28, false, fg})
}

// ToPanel turns a landscape page a quarter clockwise into the panel's
// portrait layout: page pixel (x, y) lands at panel (PanelW-1-y, x).
func ToPanel(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, PanelW, PanelH))
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			s := src.PixOffset(x, y)
			d := dst.PixOffset(PanelW-1-y, x)
			copy(dst.Pix[d:d+4], src.Pix[s:s+4])
		}
	}
	return dst
}

// BMP encodes a panel-layout image as the 24-bit top-down BMP U-Boot shows
// as the boot logo (logo.bmp in the boot image's resource).
func BMP(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	row := (w*3 + 3) &^ 3
	size := 54 + row*h
	b := make([]byte, size)
	le32 := func(o int, v uint32) { b[o], b[o+1], b[o+2], b[o+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24) }
	b[0], b[1] = 'B', 'M'
	le32(2, uint32(size))
	le32(10, 54)
	le32(14, 40)
	le32(18, uint32(w))
	le32(22, uint32(int32(-h))) // negative: rows top to bottom
	b[26], b[28] = 1, 24
	le32(34, uint32(row*h))
	le32(38, 2835)
	le32(42, 2835)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := img.PixOffset(x, y)
			d := 54 + y*row + x*3
			b[d], b[d+1], b[d+2] = img.Pix[s+2], img.Pix[s+1], img.Pix[s]
		}
	}
	return b
}
