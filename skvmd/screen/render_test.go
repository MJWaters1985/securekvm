// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inkBox is the bounding box of the non-black pixels.
func inkBox(img *image.RGBA) image.Rectangle {
	var r image.Rectangle
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			o := img.PixOffset(x, y)
			if img.Pix[o] > 40 || img.Pix[o+1] > 40 || img.Pix[o+2] > 40 {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return r
}

// SKVM_SCREEN_DUMP=dir writes each page as a PNG to look at.
func TestPages(t *testing.T) {
	pages := map[string]*image.RGBA{
		"splash": Splash("Starting…"),
		"clock":  Clock("14:05", "Monday 4 December 2026"),
		"long":   Clock("12:59:59 PM", "Wednesday, September 30, 2026"),
		"nodate": Clock("14:05:09", ""),
		"moving": Moving("A very long name, 24 ch."),
	}
	dir := os.Getenv("SKVM_SCREEN_DUMP")
	for name, img := range pages {
		if img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
			t.Fatalf("%s: size %v", name, img.Bounds())
		}
		ink := inkBox(img)
		if ink.Empty() || ink.Min.X < 8 || ink.Max.X > Width-8 || ink.Min.Y < 2 || ink.Max.Y > Height-2 {
			t.Errorf("%s: text at %v, outside the page", name, ink)
		}
		if dir != "" {
			f, _ := os.Create(filepath.Join(dir, name+".png"))
			png.Encode(f, img)
			f.Close()
		}
	}
}

func TestPickerPage(t *testing.T) {
	pages := map[string][]Port{
		"picker": {{Selected: true, HDMI: true, USB: true}, {HDMI: true, USB: true}, {USB: true}, {}},
		"names": {{Name: "NAS", HDMI: true}, {Name: "Work laptop", Selected: true, HDMI: true, USB: true},
			{Name: "WWWWWWWWWWWWWWWWWWWWWWWW", HDMI: true, USB: true}, {Name: "Büro-PC unter dem Tisch"}},
	}
	pages["lock"] = pages["names"]
	for name, ports := range pages {
		img := Picker(ports, name == "lock")
		if dir := os.Getenv("SKVM_SCREEN_DUMP"); dir != "" {
			f, _ := os.Create(filepath.Join(dir, name+".png"))
			png.Encode(f, img)
			f.Close()
		}
		// The gaps between the boxes stay black: no text runs over.
		for x := 0; x < Width; x++ {
			for y := 0; y < Height; y++ {
				o := img.PixOffset(x, y)
				if boxAt(x, y, name == "lock") == 0 && (img.Pix[o] != 0 || img.Pix[o+1] != 0 || img.Pix[o+2] != 0) {
					t.Fatalf("%s: something at %d,%d between the boxes", name, x, y)
				}
			}
		}
	}
	Picker(nil, true)
	Picker(make([]Port, 9), false)
}

func TestToPanelAndBMP(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, Width, Height))
	src.Pix[src.PixOffset(0, 0)] = 255                // top-left of the page, red
	src.Pix[src.PixOffset(Width-1, Height-1)+1] = 255 // bottom-right, green
	p := ToPanel(src)
	if p.Bounds().Dx() != PanelW || p.Bounds().Dy() != PanelH {
		t.Fatalf("panel size %v", p.Bounds())
	}
	if p.Pix[p.PixOffset(PanelW-1, 0)] != 255 || p.Pix[p.PixOffset(0, PanelH-1)+1] != 255 {
		t.Fatal("page not turned a quarter clockwise")
	}
	b := BMP(p)
	if len(b) != 54+PanelW*3*PanelH || b[0] != 'B' || b[28] != 24 {
		t.Fatalf("bmp %d bytes", len(b))
	}
	// First row, last pixel: red (stored B, G, R).
	o := 54 + (PanelW-1)*3
	if b[o+2] != 255 || b[o] != 0 {
		t.Fatal("bmp pixel order")
	}
}

func TestCanShow(t *testing.T) {
	if r, ok := CanShow("Media server Büro №2 Ω"); !ok {
		t.Errorf("can't show %q", r)
	}
	for _, s := range []string{"a😀", "主机"} {
		if _, ok := CanShow(s); ok {
			t.Errorf("claims to show %q", s)
		}
	}
	// The longest name still fits the page.
	if _, w := (line{strings.Repeat("W", 24), 56, true, fg}).fit(); w > Width-2*marginX {
		t.Errorf("24 wide letters take %d pixels", w)
	}
}
