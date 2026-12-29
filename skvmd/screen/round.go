// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"skvmd/wifi"
)

// The GL-RMQ1's round touch screen: RoundSize pixels across (1.8"), so a
// row's usable width depends on how far it is from the middle.
const RoundSize = 360

const roundEdge = 4 // kept free along the rim

// Every page uses the same places and letter sizes: a title, up to four rows
// below it, and a line of keys at the bottom. A pixel is 0.13 mm, so what is
// touched should be 50 or more high and wide.
const (
	titleTop  = 28
	titleEnd  = 54
	rowsTop   = 56
	rowH      = 52
	rowW      = 248
	bottomTop = rowsTop + 4*rowH
	bottomEnd = bottomTop + 52

	titleSize   = 24
	headingSize = 34 // of pages that only tell something
	bodySize    = 20 // also on keys
	noteSize    = 16
	letterSize  = 32 // the keyboard's
)

// slot is the place of a page's row i.
func slot(i int) image.Rectangle { return row(rowsTop+i*rowH, rowsTop+(i+1)*rowH, rowW) }

// side puts keys next to each other in r.
func side(r image.Rectangle, labels ...string) []Key {
	var k []Key
	w := r.Dx() / len(labels)
	for i, l := range labels {
		k = append(k, Key{l, image.Rect(r.Min.X+i*w, r.Min.Y, r.Min.X+(i+1)*w, r.Max.Y)})
	}
	return k
}

// bottom is a page's last line of keys.
func bottom(labels ...string) []Key {
	w := rowW
	if len(labels) == 1 {
		w = 160
	}
	return side(row(bottomTop, bottomEnd, w), labels...)
}

var warn = color.RGBA{255, 176, 96, 255}

// The panel sits in the case turned a quarter clockwise, so pages are turned
// three quarters clockwise to stand upright, plus the owner's rotation.
func quarters(rotation int) int { return ((3+rotation/90)%4 + 4) % 4 }

// turn is where p lands when the square screen turns n quarters clockwise.
func turn(p image.Point, n int) image.Point {
	for range n {
		p = image.Pt(RoundSize-1-p.Y, p.X)
	}
	return p
}

// RoundToPanel turns a page into the panel's layout; rotation is the
// owner's setting in degrees clockwise.
func RoundToPanel(src *image.RGBA, rotation int) *image.RGBA {
	n := quarters(rotation)
	dst := image.NewRGBA(image.Rect(0, 0, RoundSize, RoundSize))
	for y := range RoundSize {
		for x := range RoundSize {
			to := turn(image.Pt(x, y), n)
			s, d := src.PixOffset(x, y), dst.PixOffset(to.X, to.Y)
			copy(dst.Pix[d:d+4], src.Pix[s:s+4])
		}
	}
	return dst
}

// RoundFromPanel is where on a page a touch in the panel's own coordinates is.
func RoundFromPanel(p image.Point, rotation int) image.Point {
	return turn(p, (4-quarters(rotation))%4)
}

// chord is the width usable between rows y0 and y1.
func chord(y0, y1 int) int {
	const r = RoundSize / 2
	d := float64(max(r-y0, y1-r)) // the row's edge farther from the middle
	h := float64(r - roundEdge)
	if d >= h {
		return 0
	}
	return 2 * int(math.Sqrt(h*h-d*d))
}

// row is a centred rectangle between y0 and y1, w wide at most.
func row(y0, y1, w int) image.Rectangle {
	w = min(w, chord(y0, y1))
	x := (RoundSize - w) / 2
	return image.Rect(x, y0, x+w, y1)
}

// WifiAction is what the owner asked for on the screen.
type WifiAction int

const (
	WifiNone  WifiAction = iota
	WifiScan             // look for networks, then SetNetworks
	WifiJoin             // join Config, then Joined
	WifiClose            // back to the normal screen
)

type wifiPage int

const (
	pageScanning wifiPage = iota
	pageList
	pageName     // typing a hidden network's name
	pageKind     // does the hidden network have a password?
	pagePassword // typing the password
	pageOpen     // a network without a password: are you sure?
	pageJoining
	pageResult
)

// WifiSetup is the Wi-Fi setup on a round touch screen. It only keeps track
// of the pages: the caller passes taps in, does what Tap returns, and draws
// Draw afterwards. It is not safe for use by several goroutines.
type WifiSetup struct {
	page   wifiPage
	nets   []wifi.Network
	scroll int // how far the list is dragged up, in pixels
	note   string
	text   []byte // what is being typed
	layer  int    // the keyboard's
	pan    int    // how far the letters are dragged, 0 to maxPan
	hold   hold   // a finger on the letters or the list
	Config wifi.Config
	ok     bool
	result [2]string
}

// NewWifiSetup starts on the scanning page; the caller scans at once.
func NewWifiSetup() *WifiSetup { return &WifiSetup{} }

const listRows = 4 // as many as fit; the list is dragged up and down

// listArea is where the list shows.
var listArea = slot(0).Union(slot(listRows - 1))

func (s *WifiSetup) maxScroll() int { return max(0, len(s.nets)-listRows) * rowH }

// SetNetworks shows a scan's result.
func (s *WifiSetup) SetNetworks(l []wifi.Network, err error) {
	if s.page != pageScanning {
		return
	}
	s.nets, s.scroll, s.note = l, 0, ""
	if err != nil {
		s.note = "The scan failed"
	} else if len(l) == 0 {
		s.note = "No networks found"
	}
	s.page = pageList
}

// Joined shows how joining went; address is the device's own.
func (s *WifiSetup) Joined(err error, address string) {
	if s.page != pageJoining {
		return
	}
	s.page, s.ok = pageResult, err == nil
	switch {
	case err != nil:
		s.result = [2]string{"Not connected", capital(err.Error())}
	case address == "":
		s.result = [2]string{"Connected", "Waiting for an address"}
	default:
		s.result = [2]string{"Connected", "https://" + address}
	}
	if s.ok {
		s.forget()
	}
}

func capital(s string) string {
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-32) + s[1:]
	}
	return s
}

// forget drops the password.
func (s *WifiSetup) forget() {
	clear(s.text)
	s.text = s.text[:0]
	s.Config.Password = ""
}

// Keys with a function; all others type their label.
const (
	kShift = "Shift"
	kDel   = "Del"
	kSpace = "Space"
	kBack  = "Back"
	kOK    = "OK"
	kAbc   = "abc"
	k123   = "123"
	kSym   = "#+="
)

var layers = [4][3]string{
	{"qwertyuiop", "asdfghjkl", "zxcvbnm"},
	{"QWERTYUIOP", "ASDFGHJKL", "ZXCVBNM"},
	{"1234567890", "-/:;()$&@", ".,?!'\"`"},
	{"[]{}#%^*+=", "_\\|~<>", ".,?!'\"`"},
}

// The letters are wider than the screen and are dragged left and right; the
// keys below them stay in place.
const (
	kbTop   = 62
	kbRowH  = 62
	kbEnd   = kbTop + 3*kbRowH
	kbMid   = kbEnd + 50 // between the two lines of other keys
	letterW = 60
	kbEdge  = 50 // the outermost letters can be dragged this far inside
	maxPan  = 10*letterW + 2*kbEdge - RoundSize
	dragMin = 14 // a finger that moves less is typing
)

// letters lays out a layer's letters; some lie beside the screen.
func letters(layer, pan int) []Key {
	var keys []Key
	for i, chars := range layers[layer] {
		x := kbEdge + (10-len(chars))*letterW/2 - pan
		y := kbTop + i*kbRowH
		for _, c := range chars {
			if x > -letterW && x < RoundSize {
				keys = append(keys, Key{string(c), image.Rect(x, y, x+letterW, y+kbRowH)})
			}
			x += letterW
		}
	}
	return keys
}

// keyboard lays out a layer.
func keyboard(layer, pan int) []Key {
	keys := letters(layer, pan)
	swap, other := kShift, k123
	switch layer {
	case 2:
		swap, other = kSym, kAbc
	case 3:
		swap, other = k123, kAbc
	}
	line := row(kbEnd, kbMid, RoundSize)
	x := line.Min.X
	for _, k := range []struct {
		label string
		w     int
	}{{swap, 66}, {other, 60}, {kSpace, 74}, {kDel, 60}} {
		keys = append(keys, Key{k.label, image.Rect(x, line.Min.Y, x+k.w, line.Max.Y)})
		x += k.w
	}
	return append(keys, side(row(kbMid, kbMid+44, RoundSize), kBack, kOK)...)
}

// hold is a finger on the letters or the list: it types or chooses when it
// lifts, or drags them.
type hold struct {
	on, dragged bool
	from        image.Point
	start       int // pan or scroll when the drag began
}

// Down starts a touch at p. It reports whether the finger is on the letters
// or the list: then Move and Up follow. again: the finger only seemed to
// lift, so it types and chooses nothing more.
func (s *WifiSetup) Down(p image.Point, again bool) bool {
	s.hold = hold{}
	switch s.page {
	case pageName, pagePassword:
		if p.Y < kbTop || p.Y >= kbEnd {
			return false
		}
		s.hold = hold{on: true, dragged: again, from: p, start: s.pan}
	case pageList:
		if p.Y < listArea.Min.Y || p.Y >= listArea.Max.Y {
			return false
		}
		s.hold = hold{on: true, dragged: again, from: p, start: s.scroll}
	default:
		return false
	}
	return true
}

// Move follows the finger, and reports whether the page changed.
func (s *WifiSetup) Move(p image.Point) bool {
	h := &s.hold
	if !h.on {
		return false
	}
	d := p.Sub(h.from)
	if !h.dragged {
		if max(d.X, -d.X, d.Y, -d.Y) < dragMin {
			return false
		}
		h.dragged, h.from, d = true, p, image.Point{}
	}
	if s.page == pageList {
		s.scroll = min(max(h.start-d.Y, 0), s.maxScroll())
	} else {
		s.pan = min(max(h.start-d.X, 0), maxPan)
	}
	return true
}

// Up ends the touch. held: the finger was on the letters or the list.
func (s *WifiSetup) Up() (a WifiAction, held bool) {
	h := s.hold
	s.hold = hold{}
	if h.on && !h.dragged {
		a = s.press(hit(s.keys(), h.from))
	} else if h.on && s.page == pageList {
		s.scroll = (s.scroll + rowH/2) / rowH * rowH // rest on whole rows
	}
	return a, h.on
}

// labels of the list page's own keys; rows are "row0" and so on.
const (
	kAgain = "Scan"
	kOther = "Other"
	kClose = "Close"
	kYes   = "Password"
	kNo    = "No password"
	kJoin  = "Join"
	kRetry = "Try again"
)

func rowKey(i int) string { return "row" + strconv.Itoa(i) }

// rowOf is the network a list key stands for, or -1.
func rowOf(label string) int {
	n, ok := strings.CutPrefix(label, "row")
	if i, err := strconv.Atoi(n); ok && err == nil {
		return i
	}
	return -1
}

// listRow is where network i is; it can lie outside listArea.
func (s *WifiSetup) listRow(i int) image.Rectangle {
	return slot(0).Add(image.Pt(0, i*rowH-s.scroll))
}

// keys lays out the current page.
func (s *WifiSetup) keys() []Key {
	switch s.page {
	case pageList:
		var k []Key
		for i := range s.nets {
			if v := s.listRow(i).Intersect(listArea); !v.Empty() {
				k = append(k, Key{rowKey(i), v})
			}
		}
		k = append(k, bottom(kAgain, kOther, kClose)...)
		return k
	case pageName, pagePassword:
		return keyboard(s.layer, s.pan)
	case pageKind:
		return append([]Key{{kYes, slot(2)}, {kNo, slot(3)}}, bottom(kBack)...)
	case pageOpen:
		return bottom(kJoin, kBack)
	case pageScanning:
		return bottom(kClose)
	case pageResult:
		if s.ok {
			return bottom(kClose)
		}
		return bottom(kRetry, kClose)
	}
	return nil
}

func hit(keys []Key, p image.Point) string {
	for _, k := range keys {
		if p.In(k.Rect) {
			return k.Label
		}
	}
	return ""
}

func (s *WifiSetup) typing(p wifiPage) {
	s.page, s.layer, s.pan, s.note = p, 0, maxPan/2, ""
	clear(s.text)
	s.text = s.text[:0]
}

// Tap handles a short touch at p.
func (s *WifiSetup) Tap(p image.Point) WifiAction {
	if s.Down(p, false) {
		a, _ := s.Up()
		return a
	}
	return s.press(hit(s.keys(), p))
}

func (s *WifiSetup) press(k string) WifiAction {
	switch {
	case k == "":
		return WifiNone
	case k == kClose:
		s.forget()
		return WifiClose
	}
	switch s.page {
	case pageList:
		s.note = ""
		switch k {
		case kAgain:
			s.page = pageScanning
			return WifiScan
		case kOther:
			s.Config = wifi.Config{Hidden: true}
			s.typing(pageName)
		default:
			return s.choose(s.nets[rowOf(k)])
		}
	case pageName, pagePassword:
		return s.key(k)
	case pageKind:
		switch k {
		case kYes:
			s.Config.Security = wifi.WPA2
			s.typing(pagePassword)
		case kNo:
			s.Config.Security = wifi.Open
			s.page = pageOpen
		case kBack:
			s.page = pageList
		}
	case pageOpen:
		if k == kJoin {
			s.page = pageJoining
			return WifiJoin
		}
		s.page = pageList
	case pageResult:
		if s.Config.Security.NeedsPassword() {
			s.page = pagePassword // with what was typed, to correct it
		} else {
			s.page = pageScanning
			return WifiScan
		}
	}
	return WifiNone
}

func (s *WifiSetup) choose(n wifi.Network) WifiAction {
	s.note = ""
	s.Config = wifi.Config{SSID: n.SSID, Security: n.Security}
	switch {
	case n.Security == wifi.Unsupported:
		s.note = "Not supported"
	case n.Security.NeedsPassword():
		s.typing(pagePassword)
	case n.Security == wifi.OWE:
		s.page = pageJoining
		return WifiJoin
	default:
		s.page = pageOpen
	}
	return WifiNone
}

func (s *WifiSetup) key(k string) WifiAction {
	limit := 63
	if s.page == pageName {
		limit = 32
	}
	s.note = ""
	switch k {
	case kShift:
		s.layer ^= 1
	case kAbc:
		s.layer = 0
	case k123:
		s.layer = 2
	case kSym:
		s.layer = 3
	case kDel:
		if n := len(s.text); n > 0 {
			s.text[n-1] = 0
			s.text = s.text[:n-1]
		}
	case kBack:
		s.forget()
		s.page = pageList
	case kOK:
		if s.page == pageName {
			if len(s.text) == 0 {
				s.note = "Type a name"
				return WifiNone
			}
			s.Config.SSID = append([]byte(nil), s.text...)
			s.page = pageKind
			return WifiNone
		}
		s.Config.Password = string(s.text)
		if err := s.Config.Validate(); err != nil {
			s.note = "8 to 63 characters" // all else the keys can't type
			return WifiNone
		}
		s.page = pageJoining
		return WifiJoin
	default:
		if k == kSpace {
			k = " "
		}
		if len(s.text) < limit {
			s.text = append(s.text, k...)
		}
		if s.layer == 1 {
			s.layer = 0 // one capital per Shift
		}
	}
	return WifiNone
}

// shown is s for the display: characters its font lacks become "?".
func shown(s string) string {
	out := []rune(s)
	for i, r := range out {
		if _, ok := CanShow(string(r)); !ok {
			out[i] = '?'
		}
	}
	return string(out)
}

// text draws one line centred in r, shrunk to fit and then cut at the end
// (or the start, for what is being typed). The caller holds drawMu.
func text(img *image.RGBA, s string, r image.Rectangle, size float64, bold bool, c color.RGBA, keepEnd bool) {
	f := face(bold, size)
	for size > 16 && font.MeasureString(f, s).Ceil() > r.Dx() {
		size -= 2
		f = face(bold, size)
	}
	textLine(img, s, r, size, bold, c, false, keepEnd)
}

// textLine draws one line in r, in the middle or from the left, cut to fit. The
// caller holds drawMu.
func textLine(img *image.RGBA, s string, r image.Rectangle, size float64, bold bool, c color.RGBA, left, keepEnd bool) {
	f := face(bold, size)
	rs := []rune(s)
	for len(rs) > 1 && font.MeasureString(f, string(rs)).Ceil() > r.Dx() {
		if keepEnd {
			rs = append([]rune{'…'}, rs[2:]...)
		} else {
			rs = append(rs[:len(rs)-2], '…')
		}
	}
	x := r.Min.X
	if !left {
		x += (r.Dx() - font.MeasureString(f, string(rs)).Ceil()) / 2
	}
	m := f.Metrics()
	d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: f,
		Dot: fixed.P(x, r.Min.Y+(r.Dy()+m.Ascent.Ceil()-m.Descent.Ceil())/2)}
	d.DrawString(string(rs))
}

// drawKey draws a key. The caller holds drawMu.
func drawKey(img *image.RGBA, k Key, active bool) {
	c := keyBg
	if active {
		c = keyActive
	}
	draw.Draw(img, k.Rect.Inset(2), image.NewUniform(c), image.Point{}, draw.Src)
	size := float64(bodySize)
	if utf8.RuneCountInString(k.Label) == 1 {
		size = letterSize
	}
	text(img, k.Label, k.Rect.Inset(5), size, true, fg, false)
}

// drawRow draws one of a page's rows, with right pixels kept free at its end.
// The caller holds drawMu.
func drawRow(img *image.RGBA, s string, r image.Rectangle, right int, c color.RGBA, active bool) {
	b := keyBg
	if active {
		b = keyActive
	}
	draw.Draw(img, r.Inset(2), image.NewUniform(b), image.Point{}, draw.Src)
	textLine(img, s, image.Rect(r.Min.X+16, r.Min.Y, r.Max.X-12-right, r.Max.Y), bodySize, true, c, true, false)
}

// Draw is the current page.
func (s *WifiSetup) Draw() *image.RGBA {
	name := shown(wifi.Name(s.Config.SSID))
	drawMu.Lock()
	defer drawMu.Unlock()
	img := image.NewRGBA(image.Rect(0, 0, RoundSize, RoundSize))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	put := func(s string, y0, y1 int, size float64, bold bool, c color.RGBA) {
		text(img, s, row(y0, y1, RoundSize), size, bold, c, false)
	}
	switch s.page {
	case pageScanning:
		put("Wi-Fi", titleTop, titleEnd, titleSize, true, fg)
		put("Looking for networks…", 145, 185, bodySize, false, subtle)
	case pageList:
		if s.note != "" {
			put(s.note, titleTop, titleEnd, bodySize, true, warn)
		} else {
			put("Wi-Fi", titleTop, titleEnd, titleSize, true, fg)
		}
	case pageName, pagePassword:
		// No title: the keys need the room. What went wrong takes the place
		// of the text until the next key.
		box := row(24, kbTop-2, RoundSize)
		draw.Draw(img, box, image.NewUniform(keyBg), image.Point{}, draw.Src)
		switch box = box.Inset(4); {
		case s.note != "":
			text(img, s.note, box, bodySize, false, warn, false)
		case len(s.text) > 0:
			textLine(img, string(s.text), box, bodySize, false, fg, false, true)
		case s.page == pageName:
			text(img, "Network name", box, bodySize, false, subtle, false)
		default:
			text(img, "Password", box, bodySize, false, subtle, false)
		}
	case pageKind:
		put(name, titleTop, titleEnd, titleSize, true, fg)
		put("Does it have a password?", 104, 144, bodySize, false, subtle)
	case pageOpen:
		put(name, titleTop, titleEnd, titleSize, true, fg)
		put("This network has no password.", 100, 130, bodySize, false, fg)
		put("Others nearby can see which", 138, 164, bodySize, false, subtle)
		put("devices you connect to.", 164, 190, bodySize, false, subtle)
	case pageJoining:
		put("Connecting to", 120, 150, bodySize, false, subtle)
		put(name, 152, 202, headingSize, true, fg)
	case pageResult:
		c := fg
		if !s.ok {
			c = warn
		}
		put(s.result[0], 100, 150, headingSize, true, c)
		put(s.result[1], 158, 186, bodySize, false, fg)
		if s.ok {
			put(name, 188, 216, bodySize, false, subtle)
		}
	}
	held := "" // what lifting the finger now would press
	if s.hold.on && !s.hold.dragged {
		held = hit(s.keys(), s.hold.from)
	}
	if s.page == pageList {
		part := img.SubImage(listArea).(*image.RGBA) // cuts rows at its edges
		for i, n := range s.nets {
			if r := s.listRow(i); r.Overlaps(listArea) {
				drawNetwork(part, n, r, rowKey(i) == held)
			}
		}
		if m := s.maxScroll(); m > 0 { // which part of the list this is
			const x, y, h = 311, 90, 140
			bar := h * listRows / len(s.nets)
			top := y + (h-bar)*s.scroll/m
			draw.Draw(img, image.Rect(x, y, x+4, y+h), image.NewUniform(keyBg), image.Point{}, draw.Src)
			draw.Draw(img, image.Rect(x, top, x+4, top+bar), image.NewUniform(subtle), image.Point{}, draw.Src)
		}
	}
	if s.page == pageName || s.page == pagePassword {
		for _, k := range letters(s.layer, s.pan) {
			drawKey(img, k, k.Label == held)
		}
		for y := kbTop; y < kbEnd; y++ { // not beyond the round edge
			w := (RoundSize - chord(y, y+1)) / 2
			draw.Draw(img, image.Rect(0, y, w, y+1), image.NewUniform(bg), image.Point{}, draw.Src)
			draw.Draw(img, image.Rect(RoundSize-w, y, RoundSize, y+1), image.NewUniform(bg), image.Point{}, draw.Src)
		}
	}
	for _, k := range s.keys() {
		switch {
		case (s.page == pageName || s.page == pagePassword) && k.Rect.Min.Y < kbEnd:
			// drawn above
		case s.page == pageList && rowOf(k.Label) >= 0:
			// drawn above
		case s.page == pageKind && k.Label != kBack:
			drawRow(img, k.Label, k.Rect, 0, fg, false)
		default:
			drawKey(img, k, k.Label == kOK || k.Label == kShift && s.layer == 1)
		}
	}
	return img
}

// drawNetwork draws a row of the list: the name, what it takes to join, and
// the signal. The caller holds drawMu.
func drawNetwork(img *image.RGBA, n wifi.Network, r image.Rectangle, active bool) {
	kind, c := "", fg
	switch n.Security {
	case wifi.Open:
		kind = "open"
	case wifi.Unsupported:
		kind, c = "n/a", subtle
	}
	right := 38 // the bars
	if kind != "" {
		right += 46
	}
	drawRow(img, shown(wifi.Name(n.SSID)), r, right, c, active)
	if kind != "" {
		text(img, kind, image.Rect(r.Max.X-90, r.Min.Y, r.Max.X-50, r.Max.Y), noteSize, false, subtle, false)
	}
	base := (r.Min.Y+r.Max.Y)/2 + 8
	for i := range 4 {
		c := fg
		if i >= n.Bars() {
			c = color.RGBA{84, 90, 104, 255}
		}
		x := r.Max.X - 42 + i*7
		draw.Draw(img, image.Rect(x, base-(i+1)*4, x+5, base), image.NewUniform(c), image.Point{}, draw.Src)
	}
}
