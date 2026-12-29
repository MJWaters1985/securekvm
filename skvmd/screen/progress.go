// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"math"
	"sync"
	"time"
)

// Progress is something that takes a while, on the round screen.
type Progress struct {
	Title, Status string
	Note          string // "" for none
	Percent       int
}

// Starting is the start-up page. Three programs show it one after the other:
// the start program, "skvmd boot-progress" and skvmd privd.
func Starting(percent int) Progress { return Progress{"SecureKVM", "Starting…", "", percent} }

// Where the start-up page's bar stands. A whole start takes about 30 s from
// the start program on (measured on the device); the kernels show nothing new
// while they start, so the bar rests between BootChecked and BootKernel.
const (
	BootAttached = 20 // the start program has read the flash's tables
	BootChecked  = 28 // and starts a slot
	BootKernel   = 55 // the slot's kernel runs its first program
	BootData     = 58 // the settings are readable
	BootWifi     = 75 // the Wi-Fi client runs
	BootNetwork  = 96 // the network was given its time; skvmd is next
)

// progressBar is the bar's place: a pill in the middle of the page.
var progressBar = image.Rect(60, 214, 300, 230)

// RoundProgress is a page with a progress bar.
func RoundProgress(p Progress) *image.RGBA {
	img := roundPage(roundLine{p.Title, 108, 164, headingSize + 8, true, fg},
		roundLine{p.Status, 172, 202, bodySize, false, subtle},
		roundLine{p.Note, 242, 270, bodySize, false, subtle})
	pill(img, progressBar, keyBg)
	r := progressBar
	if w := r.Dx() * min(max(p.Percent, 0), 100) / 100; w > 0 {
		r.Max.X = r.Min.X + max(w, r.Dy()) // never less than a dot
		pill(img, r, warn)
	}
	return img
}

// BootLogo is the picture for the GL-RMQ1's bootloader, a BMP: the start-up
// page before anything has happened, so that the start program's first page
// only makes the bar grow. The bootloader reads the header but hands the rows
// to the panel as they are, first row at the top; in a BMP with a positive
// height the bottom one is first. So other programs show this file upside
// down, as they do the vendor's. It doesn't understand a negative height.
func BootLogo(rotation int) []byte {
	img := RoundToPanel(RoundProgress(Starting(0)), rotation)
	const row = RoundSize * 3
	b := make([]byte, 54, 54+row*RoundSize)
	copy(b, "BM")
	le := binary.LittleEndian
	le.PutUint32(b[2:], uint32(cap(b)))
	le.PutUint32(b[10:], 54) // where the rows begin
	le.PutUint32(b[14:], 40) // the rest of the header
	le.PutUint32(b[18:], RoundSize)
	le.PutUint32(b[22:], RoundSize)
	le.PutUint16(b[26:], 1)
	le.PutUint16(b[28:], 24)
	le.PutUint32(b[34:], row*RoundSize)
	le.PutUint32(b[38:], 3780)
	le.PutUint32(b[42:], 3780)
	for i := 0; i < len(img.Pix); i += 4 {
		b = append(b, img.Pix[i+2], img.Pix[i+1], img.Pix[i])
	}
	return b
}

// pill fills r with round ends.
func pill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	h := float64(r.Dy()) / 2
	for y := range r.Dy() {
		d := h - float64(y) - 0.5
		in := int(math.Round(h - math.Sqrt(h*h-d*d)))
		draw.Draw(img, image.Rect(r.Min.X+in, r.Min.Y+y, r.Max.X-in, r.Min.Y+y+1), image.NewUniform(c), image.Point{}, draw.Src)
	}
}

// Bar is how far something is. A step whose own progress isn't known moves
// for as long as it usually takes and then waits at its end: the bar never
// passes a step that isn't done.
type Bar struct {
	mu       sync.Mutex
	from, to int
	began    time.Time
	usual    time.Duration
}

// Set puts the bar at percent; it never goes back.
func (b *Bar) Set(percent int) { b.Step(percent, 0) }

// Step begins a step that ends at percent and usually takes d.
func (b *Bar) Step(percent int, d time.Duration) { b.step(percent, d, time.Now()) }

func (b *Bar) step(percent int, d time.Duration, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.at(now)
	b.from, b.to, b.began, b.usual = at, max(at, percent), now, d
	if d == 0 {
		b.from = b.to
	}
}

// Percent is where the bar is now.
func (b *Bar) Percent() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.at(time.Now())
}

func (b *Bar) at(now time.Time) int {
	if b.usual <= 0 || now.Sub(b.began) >= b.usual {
		return b.to
	}
	return b.from + int(int64(b.to-b.from)*int64(max(0, now.Sub(b.began)))/int64(b.usual))
}
