// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skvmd/wifi"
)

var testNets = []wifi.Network{
	{SSID: []byte("Home"), Security: wifi.WPA2, Signal: -48},
	{SSID: []byte("Café Zentral Gäste und Freunde 5G"[:32]), Security: wifi.Open, Signal: -60},
	{SSID: []byte("Office"), Security: wifi.Unsupported, Signal: -70},
	{SSID: []byte("Upstairs"), Security: wifi.WPA3, Signal: -80},
	{SSID: []byte("网络"), Security: wifi.OWE, Signal: -85},
}

func inCircle(p image.Point) bool {
	d := p.Sub(image.Pt(RoundSize/2, RoundSize/2))
	return d.X*d.X+d.Y*d.Y <= RoundSize*RoundSize/4
}

// checkPage: every key lies on the round screen and overlaps no other, and
// nothing is drawn outside the circle.
func checkPage(t *testing.T, name string, s *WifiSetup) {
	t.Helper()
	keys := s.keys()
	for i, k := range keys {
		r := k.Rect
		if (s.page == pageName || s.page == pagePassword) && r.Min.Y < kbEnd {
			continue // can be beside the screen: TestKeyboardDrag
		}
		for _, p := range []image.Point{r.Min, {X: r.Max.X, Y: r.Min.Y}, {X: r.Min.X, Y: r.Max.Y}, r.Max} {
			if !inCircle(p) {
				t.Errorf("%s: key %q: corner %v is off the screen", name, k.Label, p)
			}
		}
		if r.Dx() < 60 || r.Dy() < 44 {
			t.Errorf("%s: key %q is too small: %v", name, k.Label, r.Size())
		}
		for _, o := range keys[:i] {
			if r.Overlaps(o.Rect) {
				t.Errorf("%s: %q overlaps %q", name, k.Label, o.Label)
			}
		}
		if got := hit(keys, r.Min.Add(r.Size().Div(2))); got != k.Label {
			t.Errorf("%s: middle of %q is %q", name, k.Label, got)
		}
	}
	checkDrawn(t, name, s)
}

// checkDrawn: nothing is drawn outside the circle.
func checkDrawn(t *testing.T, name string, s *WifiSetup) {
	t.Helper()
	img := s.Draw()
	for y := range RoundSize {
		for x := range RoundSize {
			if img.RGBAAt(x, y) != bg && !inCircle(image.Pt(x, y)) {
				t.Errorf("%s: drawn outside the circle at %d,%d", name, x, y)
				return
			}
		}
	}
	if dir := os.Getenv("SKVM_SCREEN_DUMP"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "round-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
}

// touch taps the middle of a key.
func touch(t *testing.T, s *WifiSetup, label string) WifiAction {
	t.Helper()
	reach(s, label)
	for _, k := range s.keys() {
		if k.Label == label {
			return s.Tap(k.Rect.Min.Add(k.Rect.Size().Div(2)))
		}
	}
	t.Fatalf("no key %q on page %d", label, s.page)
	return WifiNone
}

// whole reports whether all of r is on the screen.
func whole(r image.Rectangle) bool {
	for _, p := range []image.Point{r.Min, {X: r.Max.X, Y: r.Min.Y}, {X: r.Min.X, Y: r.Max.Y}, r.Max} {
		if !inCircle(p) {
			return false
		}
	}
	return true
}

// reach drags the letters until label is on the screen.
func reach(s *WifiSetup, label string) {
	if s.page != pageName && s.page != pagePassword {
		return
	}
	for pan := range maxPan + 1 {
		for _, k := range letters(s.layer, pan) {
			if k.Label == label && whole(k.Rect) {
				from := image.Pt(180, kbTop+10)
				s.Down(from, false)
				s.Move(from.Add(image.Pt(0, dragMin))) // the drag starts here
				s.Move(from.Add(image.Pt(s.pan-pan, 0)))
				s.Up()
				return
			}
		}
	}
}

// Every letter can be dragged wholly onto the screen, and dragging types
// nothing.
func TestKeyboardDrag(t *testing.T) {
	s := NewWifiSetup()
	s.SetNetworks(testNets, nil)
	touch(t, s, "row0")
	for i, l := range layers {
		s.layer = i
		for _, c := range l[0] + l[1] + l[2] {
			reach(s, string(c))
			ok := false
			for _, k := range letters(i, s.pan) {
				ok = ok || k.Label == string(c) && whole(k.Rect)
			}
			if !ok {
				t.Errorf("layer %d: %q can't be reached", i, c)
			}
		}
	}
	if len(s.text) != 0 {
		t.Errorf("dragging typed %q", s.text)
	}
	s.layer, s.pan = 0, 0
	q := letters(0, 0)[0].Rect.Min.Add(image.Pt(20, 20))
	up := func(want string) {
		t.Helper()
		if _, held := s.Up(); !held || string(s.text) != want {
			t.Errorf("held %v, typed %q, want %q", held, s.text, want)
		}
	}
	s.Down(q, false)
	if s.Move(q.Add(image.Pt(dragMin-1, 1-dragMin))) {
		t.Error("a trembling finger dragged")
	}
	up("q")
	s.Down(q, false)
	s.Move(q.Add(image.Pt(-dragMin, 0)))
	s.Move(q.Add(image.Pt(-dragMin-30, 0)))
	if s.pan != 30 {
		t.Error("dragged by", s.pan)
	}
	s.Move(q.Add(image.Pt(-9999, 0)))
	if s.pan != maxPan {
		t.Error("dragged by", s.pan)
	}
	s.Move(q) // back where it began: still a drag
	up("q")
	s.Down(q, true) // the same touch again
	up("q")
	if _, held := s.Up(); held {
		t.Error("lifted twice")
	}
	if s.Move(q) || s.Down(image.Pt(180, kbEnd+10), false) {
		t.Error("the keys below the letters can be dragged")
	}
}

// The list follows the finger, stops at its ends and rests on whole rows;
// dragging chooses nothing, and every network can be chosen.
func TestListDrag(t *testing.T) {
	var nets []wifi.Network
	for i := range 23 {
		nets = append(nets, wifi.Network{SSID: []byte{'n', byte('a' + i)}, Security: wifi.WPA2, Signal: -50})
	}
	s := NewWifiSetup()
	s.SetNetworks(nets, nil)
	at := image.Pt(180, 200)
	drag := func(dy, want int) {
		t.Helper()
		s.Down(at, false)
		s.Move(at.Add(image.Pt(0, dragMin))) // the drag starts here
		s.Move(at.Add(image.Pt(0, dragMin+dy)))
		if a, held := s.Up(); a != WifiNone || !held || s.page != pageList || s.scroll != want {
			t.Errorf("dragged %d: action %v, held %v, page %d, scroll %d, want %d", dy, a, held, s.page, s.scroll, want)
		}
	}
	drag(100, 0)
	drag(-rowH/2+1, 0)
	drag(-rowH/2, rowH)
	drag(-2*rowH-5, 3*rowH)
	drag(9999, 0)
	drag(-9999, 19*rowH)
	checkPage(t, "list-long", s)

	s.Down(at, false)
	if s.Move(at.Add(image.Pt(1-dragMin, dragMin-1))) {
		t.Error("a trembling finger dragged")
	}
	s.Up()
	if s.page != pagePassword || string(s.Config.SSID) != "nv" {
		t.Errorf("chose %q on page %d", s.Config.SSID, s.page)
	}
	s.page = pageList
	s.Down(at, true) // the same touch again
	if s.Up(); s.page != pageList {
		t.Error("a finger that only seemed to lift chose a network")
	}
	for i, n := range nets {
		s.page, s.scroll = pageList, min(i*rowH, s.maxScroll())
		if touch(t, s, rowKey(i)); string(s.Config.SSID) != string(n.SSID) {
			t.Errorf("row %d chose %q", i, s.Config.SSID)
		}
	}
	// A short list stays, and the empty place below it does nothing.
	s = NewWifiSetup()
	s.SetNetworks(nets[:2], nil)
	drag(-150, 0)
	if s.Tap(at); s.page != pageList {
		t.Error("the empty part of the list did something")
	}
}

// typeText types s as a person would, changing the keyboard when needed.
func typeText(t *testing.T, s *WifiSetup, text string) {
	t.Helper()
	for _, c := range text {
		k := string(c)
		if k == " " {
			touch(t, s, kSpace)
			continue
		}
		layer := -1
		for i, l := range layers {
			if strings.Contains(l[0]+l[1]+l[2], k) {
				layer = i
				break
			}
		}
		if layer < 0 {
			t.Fatalf("%q can't be typed", k)
		}
		if s.layer != layer {
			if s.layer >= 2 && layer < 2 {
				touch(t, s, kAbc)
			}
			switch {
			case layer == 1:
				touch(t, s, kShift)
			case layer == 2:
				touch(t, s, k123)
			case layer == 3 && s.layer < 2:
				touch(t, s, k123)
				touch(t, s, kSym)
			case layer == 3:
				touch(t, s, kSym)
			}
		}
		touch(t, s, k)
	}
}

func TestWifiJoin(t *testing.T) {
	s := NewWifiSetup()
	checkPage(t, "scanning", s)
	s.SetNetworks(testNets, nil)
	checkPage(t, "list", s)
	s.Down(image.Pt(180, 200), false)
	checkPage(t, "list-held", s)
	s.Move(image.Pt(180, 180))
	s.Move(image.Pt(180, 160))
	checkDrawn(t, "list-dragged", s) // rows are cut at the list's edges
	s.Move(image.Pt(180, 100))
	s.Up()
	checkPage(t, "list-end", s)
	s.scroll = 0
	touch(t, s, "row2")
	if s.page != pageList || s.note == "" {
		t.Error("an unsupported network was accepted")
	}
	checkPage(t, "unsupported", s)

	touch(t, s, "row0")
	typeText(t, s, "abc")
	if a := touch(t, s, kOK); a != WifiNone || s.note == "" {
		t.Error("a short password was accepted")
	}
	checkPage(t, "short", s)
	for range 5 {
		touch(t, s, kDel)
	}
	// Every character a password can have can be typed.
	var all []byte
	for c := byte(0x20); c < 0x7f; c++ {
		all = append(all, c)
	}
	for _, part := range [][]byte{all[:48], all[48:]} {
		typeText(t, s, string(part))
		if string(s.text) != string(part) {
			t.Fatalf("typed %q, got %q", part, s.text)
		}
		for i := range layers {
			s.layer = i
			checkPage(t, "keys"+string(rune('0'+i)), s)
		}
		s.typing(pagePassword)
	}
	s.pan = 0
	checkPage(t, "keys-left", s)
	s.pan = maxPan
	s.Down(image.Pt(180, kbTop+20), false)
	checkPage(t, "keys-right", s)
	s.typing(pagePassword)
	typeText(t, s, "Correct 1!")
	if a := touch(t, s, kOK); a != WifiJoin || s.Config.Password != "Correct 1!" || string(s.Config.SSID) != "Home" {
		t.Fatal(a, s.Config)
	}
	checkPage(t, "joining", s)
	if a := s.Tap(image.Pt(180, 180)); a != WifiNone {
		t.Error("a tap while joining did something")
	}
	s.Joined(wifi.ErrPassword, "")
	checkPage(t, "failed", s)
	touch(t, s, kRetry)
	if s.page != pagePassword || string(s.text) != "Correct 1!" {
		t.Error("the password can't be corrected")
	}
	touch(t, s, kOK)
	s.Joined(nil, "192.0.2.10")
	checkPage(t, "connected", s)
	if s.Config.Password != "" || len(s.text) != 0 {
		t.Error("the password is still in memory after joining")
	}
	if touch(t, s, kClose) != WifiClose {
		t.Error("Close does not close")
	}
}

func TestWifiOpenAndHidden(t *testing.T) {
	s := NewWifiSetup()
	s.SetNetworks(testNets, nil)
	if a := touch(t, s, "row1"); a != WifiNone {
		t.Error("joined a network without a password unasked")
	}
	checkPage(t, "open", s)
	if a := touch(t, s, kJoin); a != WifiJoin || s.Config.Security != wifi.Open {
		t.Error(a, s.Config)
	}
	s.Joined(errors.New("could not connect to the network"), "")
	if a := touch(t, s, kRetry); a != WifiScan {
		t.Error(a)
	}
	s.SetNetworks(nil, nil)
	checkPage(t, "none", s)
	touch(t, s, kOther)
	touch(t, s, kOK)
	if s.page != pageName {
		t.Error("an empty name was accepted")
	}
	typeText(t, s, "Hidden Net")
	checkPage(t, "name", s)
	touch(t, s, kOK)
	checkPage(t, "kind", s)
	touch(t, s, kYes)
	typeText(t, s, "password")
	if a := touch(t, s, kOK); a != WifiJoin || !s.Config.Hidden || string(s.Config.SSID) != "Hidden Net" {
		t.Error(a, s.Config)
	}
}

func FuzzWifiTaps(f *testing.F) {
	f.Add([]byte{90, 50, 90, 80, 100, 90})
	f.Fuzz(func(t *testing.T, b []byte) {
		s := NewWifiSetup()
		s.SetNetworks(testNets, nil)
		for i := 0; i+1 < len(b); i += 2 {
			switch s.Tap(image.Pt(int(b[i])*360/256, int(b[i+1])*360/256)) {
			case WifiScan:
				s.SetNetworks(testNets, nil)
			case WifiJoin:
				if err := s.Config.Validate(); err != nil {
					t.Fatal(err)
				}
				s.Joined(wifi.ErrNotFound, "")
			}
		}
	})
}

func TestRoundToPanel(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, RoundSize, RoundSize))
	for y := range RoundSize {
		for x := range RoundSize {
			copy(src.Pix[src.PixOffset(x, y):], []byte{byte(x), byte(y), byte(x>>8 | y>>8<<1), 255})
		}
	}
	const end, mid = RoundSize - 1, RoundSize / 2
	// Where the middle of the page's top edge is on the panel.
	for rotation, top := range map[int]image.Point{0: {0, end - mid}, 90: {mid, 0}, 180: {end, mid}, 270: {end - mid, end}} {
		dst := RoundToPanel(src, rotation)
		if got, want := dst.RGBAAt(top.X, top.Y), src.RGBAAt(mid, 0); got != want {
			t.Errorf("%d: panel %v = %v, want the page's top middle %v", rotation, top, got, want)
		}
		for y := range RoundSize {
			for x := range RoundSize {
				at := RoundFromPanel(image.Pt(x, y), rotation)
				if !at.In(src.Bounds()) || dst.RGBAAt(x, y) != src.RGBAAt(at.X, at.Y) {
					t.Fatalf("%d: panel (%d,%d): touch maps to %v, which shows something else", rotation, x, y, at)
				}
			}
		}
	}
}
