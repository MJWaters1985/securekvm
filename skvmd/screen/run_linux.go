// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"skvmd/settings"
)

// Screen runs the front display: the boot screen until skvmd serves and the
// clock is set, then the date and time; the backlight follows the setting's
// level and dimming periods. Touching it can open the picker (picker.go).
type Screen struct {
	d        panel
	poke     chan struct{}
	ready    atomic.Bool
	prompt   atomic.Value // string: a change waiting for the button
	msg      atomic.Pointer[message]
	page     atomic.Pointer[customPage]
	progress atomic.Pointer[Progress]
	locked   atomic.Bool
	log      *log.Logger
	round    bool // the RMQ1's
	home     atomic.Pointer[func() Home]
	rotation atomic.Int32 // of the picture on the round screen

	idle idle

	ctlPath  string // the controller driver's status, "" if none
	ctlWoken bool   // the display was restarted to start the controller
	mu       sync.Mutex
	ctl      *Controller // last read

	touches chan panelTouch
	picks   chan pick     // the last choice, for WaitPick
	in      touchInput    // nil without touch input or a port switch
	guard   Guard         // set before touches are read
	open    atomic.Bool   // open the picker
	waiting chan struct{} // closed when another WaitPick takes over (under mu)
}

// Guard is the PIN lock (skvmd/pinlock). It is asked first about every
// touch.
type Guard interface {
	// Tap is a finger that comes down on the page. It reports whether the
	// lock took it; the picker gets it otherwise.
	Tap(p image.Point) bool
	Lift() // the finger of a touch it took is gone
	On() bool
	LockNow(how string) error
}

// pick is a computer chosen on the picker.
type pick struct {
	port int
	at   time.Time
}

// pickValid: a choice skvmd didn't take in this time doesn't count any
// more, so nothing switches long after someone touched the screen.
const pickValid = 3 * time.Second

// message is shown over everything else until its time is up.
type message struct {
	title, sub string
	until      time.Time
	danger     bool
}

func (m *message) shown(now time.Time) bool { return now.Before(m.until) }

// clockValid: before the clock is set (no RTC; NTP not synced yet) the time
// reads 1970.
func clockValid(t time.Time) bool { return t.Year() >= 2025 }

// Start opens the display and starts drawing; nil if there is no display.
func Start(logger *log.Logger) *Screen {
	if !settings.ScreenPresent() {
		return nil
	}
	d, err := Open()
	if err != nil {
		logger.Printf("front display: %v", err)
		return nil
	}
	d.wait = true
	var in touchInput
	if sw, _ := settings.Switch(); sw.Present {
		if f, err := openTouch(); err != nil {
			logger.Printf("front display: %v", err)
		} else {
			f.Close()
			in = openTouch
		}
	}
	s := start(d, in, logger)
	w, h := d.Size()
	s.round = w == RoundSize && h == RoundSize
	return s
}

// touchInput opens the touch input of the RM4PE's display. The RMQ1's
// touches are read in privd (skvmd/touch).
type touchInput func() (io.ReadCloser, error)

// panel is the display (drm_linux.go).
type panel interface {
	Show(*image.RGBA) error
	Keep() error
	Shown() bool
	Restart() error
}

// start prepares the display d; in is its touch input, nil for none.
func start(d panel, in touchInput, logger *log.Logger) *Screen {
	s := &Screen{poke: make(chan struct{}, 1), log: logger, ctlPath: findController(),
		picks: make(chan pick, 1), touches: make(chan panelTouch), in: in}
	s.idle.active(time.Now())
	s.prompt.Store("")
	s.d = d
	return s
}

// Run starts drawing and reading the touches. The lock comes first (nil for
// none), so no touch gets past it.
func (s *Screen) Run(g Guard) {
	if s == nil {
		return
	}
	s.guard = g
	go s.run(s.d)
	if s.in != nil {
		go s.readTouches()
	}
}

// readTouches reads the touches for as long as the program runs.
func (s *Screen) readTouches() {
	for failed := false; ; time.Sleep(5 * time.Second) {
		in, err := s.in()
		if err == nil {
			failed = false
			var o owner
			err = readTouches(in, time.Now, func(t panelTouch) { s.touches <- s.route(&o, t) })
			in.Close()
		}
		if !failed {
			s.log.Printf("front display: touch: %v", err)
		}
		failed = true
	}
}

// owner is who gets the reports of the finger on the screen. The one that got
// it when it came down also gets the rest, so the finger on a key of the lock
// doesn't end up on the picker behind it.
type owner struct {
	down, lock bool
	up         time.Time
}

// flicker: a finger that seems to leave and come back sooner is still the
// same press, so one press never gives two digits.
const flicker = 60 * time.Millisecond

// route marks a report that is for the lock.
func (s *Screen) route(o *owner, t panelTouch) panelTouch {
	switch {
	case t.lost:
		*o = owner{}
	case t.down && !o.down:
		o.down = true
		if o.lock && t.at.Sub(o.up) < flicker {
			break
		}
		if m := s.msg.Load(); m != nil {
			t.covered = m.shown(t.at)
			s.Message("", "", 0) // it may cover the keys
		}
		o.lock = s.guard != nil && s.guard.Tap(image.Pt(t.x, t.y))
	case !t.down:
		o.down, o.up = false, t.at
		if o.lock && s.guard != nil {
			s.guard.Lift()
		}
	}
	t.locks = o.lock
	return t
}

// Refresh redraws now (after a setting changed).
func (s *Screen) Refresh() {
	if s == nil {
		return
	}
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// Message shows a short message for d; an empty title ends it.
func (s *Screen) Message(title, sub string, d time.Duration) { s.message(title, sub, d, false) }

// Warn is Message in red.
func (s *Screen) Warn(title, sub string, d time.Duration) { s.message(title, sub, d, true) }

func (s *Screen) message(title, sub string, d time.Duration, danger bool) {
	if s == nil {
		return
	}
	if title == "" {
		s.msg.Store(nil)
	} else {
		s.msg.Store(&message{title, sub, time.Now().Add(d), danger})
		s.idle.active(time.Now())
	}
	s.Refresh()
}

// Progress shows how far something is, over everything else, until it is
// called with nil. Touches do nothing meanwhile (Busy). Only on the round
// screen.
func (s *Screen) Progress(p *Progress) {
	if s == nil || !s.round {
		return
	}
	if old := s.progress.Swap(p); old != nil && p != nil && *old == *p {
		return
	}
	s.idle.active(time.Now())
	s.Refresh()
}

// Busy reports whether Progress is on the screen.
func (s *Screen) Busy() bool { return s != nil && s.progress.Load() != nil }

// Dismiss ends a message, and reports whether one was on the screen: the
// touch that ends it must not press what is below.
func (s *Screen) Dismiss() bool {
	if s == nil {
		return false
	}
	m := s.msg.Swap(nil)
	if m == nil || !time.Now().Before(m.until) {
		return false
	}
	s.Refresh()
	return true
}

// Touched counts a touch, and reports whether the screen had turned itself
// off: that touch only turns it on again.
func (s *Screen) Touched() bool {
	if s == nil || !s.idle.touch(time.Now()) {
		return false
	}
	s.Refresh()
	return true
}

// Round reports whether this is the RMQ1's round screen.
func (s *Screen) Round() bool { return s != nil && s.round }

// FromPanel is where on the round screen's page a touch in the panel's own
// coordinates is.
func (s *Screen) FromPanel(p image.Point) image.Point {
	return RoundFromPanel(p, int(s.rotation.Load()))
}

// Wake turns the round screen on, as if it had been touched.
func (s *Screen) Wake() {
	if s != nil {
		s.idle.active(time.Now())
		s.Refresh()
	}
}

// SetHome gives the round screen what it shows about the network.
func (s *Screen) SetHome(f func() Home) {
	if s != nil {
		s.home.Store(&f)
		s.Refresh()
	}
}

func (s *Screen) homeNow() Home {
	if f := s.home.Load(); f != nil {
		return (*f)()
	}
	return Home{}
}

// The pages, for this screen's shape; run turns the round ones for the panel.

func (s *Screen) splashPage(status string) *image.RGBA {
	if s.round {
		return RoundProgress(Starting(BootNetwork))
	}
	return ToPanel(Splash(status))
}

func (s *Screen) messagePage(m *message) *image.RGBA {
	switch {
	case s.round:
		return RoundMessage(m.title, m.sub)
	case m.danger:
		return ToPanel(Warning(m.title, m.sub))
	}
	return ToPanel(Message(m.title, m.sub))
}

func (s *Screen) confirmPage(summary string, locked bool) *image.RGBA {
	switch {
	case s.round:
		return RoundConfirm(summary)
	case locked:
		return ToPanel(ConfirmLocked(summary))
	}
	return ToPanel(Confirm(summary))
}

func (s *Screen) custom(img *image.RGBA) *image.RGBA {
	if s.round {
		return img
	}
	return ToPanel(img)
}

// Prompt shows a change waiting for the button ("" for none): the owner
// checks on the device itself what the press will confirm. It ends a
// message.
func (s *Screen) Prompt(summary string) {
	if s == nil {
		return
	}
	s.msg.Store(nil)
	s.prompt.Store(summary)
	s.Refresh()
}

// Touch reports whether the display can be touched.
func (s *Screen) Touch() bool { return s != nil && s.in != nil }

// CanPick reports whether a touch opens the picker now.
func (s *Screen) CanPick() bool {
	return s.Touch() && s.ready.Load() && s.prompt.Load().(string) == "" && settings.Screen().TouchSwitch
}

// OpenPicker opens it without a touch, after the right PIN.
func (s *Screen) OpenPicker() {
	if s == nil {
		return
	}
	s.open.Store(true)
	s.Refresh()
}

// WaitPick waits for someone to choose a computer on the display and
// returns its port, or 0 when timeout passes or a newer call takes over.
// The display only asks: skvmd stops what it is typing and then switches,
// as it does for the web page.
func (s *Screen) WaitPick(timeout time.Duration) int {
	me := make(chan struct{})
	s.mu.Lock()
	if s.waiting != nil {
		close(s.waiting)
	}
	s.waiting = me
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.waiting == me {
			s.waiting = nil
		}
		s.mu.Unlock()
	}()
	end := time.After(timeout)
	for {
		select {
		case p := <-s.picks:
			if time.Since(p.at) < pickValid {
				return p.port
			}
		case <-me:
			return 0
		case <-end:
			return 0
		}
	}
}

// choose hands a choice to WaitPick, in place of one not taken yet.
func (s *Screen) choose(port int, now time.Time) {
	select {
	case <-s.picks:
	default:
	}
	s.picks <- pick{port, now} // only run sends, so there is room
}

// customPage is shown in place of the clock or a prompt; id tells pages
// apart.
type customPage struct {
	id  string
	img *image.RGBA
}

// Locked marks the clock while the device is locked, and says so when a
// change waits for the button.
func (s *Screen) Locked(on bool) {
	if s == nil {
		return
	}
	s.locked.Store(on)
	s.Refresh()
}

// Page shows img in place of the clock or a prompt until it is called with nil. id
// changes when the picture does.
func (s *Screen) Page(id string, img *image.RGBA) {
	if s == nil {
		return
	}
	if img == nil {
		s.page.Store(nil)
	} else {
		s.page.Store(&customPage{id, img})
		s.idle.active(time.Now())
	}
	s.Refresh()
}

// Ready switches from the boot screen to the clock once it is set.
func (s *Screen) Ready() {
	if s == nil {
		return
	}
	s.ready.Store(true)
	s.Refresh()
}

// Controller is the screen controller's keep-alive status; nil when the
// device has none.
func (s *Screen) Controller() *Controller {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctl
}

// controllerCheckEvery: how soon the display restarts after the driver
// has reset the controller.
const controllerCheckEvery = 2 * time.Second

// checkController reads the driver's status. When the driver has reset the
// controller since the last read, the display pipeline is restarted too
// (the panel's init sequence again), in case the controller's reset did
// not bring the picture back by itself; it returns true then.
func (s *Screen) checkController(d panel) bool {
	if s.ctlPath == "" {
		return false
	}
	raw, err := os.ReadFile(s.ctlPath)
	if err != nil {
		return false
	}
	c := parseController(string(raw), time.Now(), uptime())
	s.mu.Lock()
	prev := s.ctl
	s.ctl = &c
	s.mu.Unlock()
	if !d.Shown() {
		return false
	}
	// The controller's touch side (and with it the keep-alive) only runs
	// once the kernel has set the panel up; at boot the panel still runs
	// U-Boot's setup, so restart the display once.
	if c.State == "starting" && !s.ctlWoken {
		s.ctlWoken = true
		s.log.Printf("front display: starting the screen controller's keep-alive")
		if err := d.Restart(); err != nil {
			s.log.Printf("front display: %v", err)
		}
		return true
	}
	if prev == nil || c.Repairs <= prev.Repairs {
		return false
	}
	s.log.Printf("front display: the controller was reset (%s); restarting the display", c.LastReason)
	if err := d.Restart(); err != nil {
		s.log.Printf("front display: %v", err)
	}
	return true
}

// homeEvery: how soon the round screen notices a new address.
const homeEvery = 5 * time.Second

func findController() string {
	m, _ := filepath.Glob("/sys/bus/i2c/drivers/axs15205/*/status")
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

func uptime() time.Duration {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _, _ := strings.Cut(string(raw), " ")
	sec, err := strconv.ParseFloat(f, 64)
	if err != nil {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}

func (s *Screen) run(d panel) {
	var (
		lastText  string
		lastLevel = -1
		bl        = findBacklight()
		failed    bool
		pk        picker
		moving    pick // the choice skvmd is switching to
	)
	for {
		if s.checkController(d) {
			lastLevel = -1 // set the backlight again
		}
		cfg := settings.Screen()
		now := time.Now().In(settings.Location())
		show := func(img *image.RGBA) error {
			if !s.round {
				return d.Show(img)
			}
			err := d.Show(RoundToPanel(img, cfg.Rotation))
			if err == nil {
				s.rotation.Store(int32(cfg.Rotation))
			}
			return err
		}
		var (
			text string
			draw func() error
		)
		prompt := s.prompt.Load().(string)
		var sw settings.SwitchState
		msg := s.msg.Load()
		page := s.page.Load()
		progress := s.progress.Load()
		locked := s.locked.Load()
		if msg != nil && !msg.shown(time.Now()) {
			msg = nil
		}
		wanted := s.open.Swap(false)
		if pk.expire(time.Now()); prompt != "" || locked || !cfg.TouchSwitch || !s.ready.Load() {
			pk.close()
			moving = pick{}
		} else {
			if wanted {
				pk.show(time.Now(), time.Duration(cfg.PickerSeconds)*time.Second)
			}
			if pk.open || moving.port != 0 {
				sw, _ = settings.Switch()
				sw.Names = settings.SwitchNames()
			}
			if moving.port != 0 && sw.Port == moving.port { // done: show it
				moving = pick{}
				pk.show(time.Now(), pickDone)
			} else if moving.port != 0 && time.Since(moving.at) > pickGiveUp {
				s.log.Printf("front display: computer %d was chosen but not switched to", moving.port)
				moving = pick{}
				pk.show(time.Now(), pickDone)
			}
		}
		if !pk.open { // not while someone looks at it: the boxes would move
			pk.lock = s.guard != nil && s.guard.On()
		}
		switch {
		case progress != nil:
			text = fmt.Sprintf("progress\n%+v", *progress)
			draw = func() error {
				err := show(RoundProgress(*progress))
				if err == nil {
					err = d.Keep() // it may end with a restart
				}
				return err
			}
		case msg != nil:
			text = "message\n" + msg.title + "\n" + msg.sub
			draw = func() error { return show(s.messagePage(msg)) }
		case page != nil:
			text = "page\n" + page.id
			draw = func() error { return show(s.custom(page.img)) }
		case prompt != "" && locked:
			text = "unlock\n" + prompt
			draw = func() error { return show(s.confirmPage(prompt, true)) }
		case prompt != "":
			text = "confirm\n" + prompt
			draw = func() error { return show(s.confirmPage(prompt, false)) }
		case !s.ready.Load():
			text = "boot"
			draw = func() error { return show(s.splashPage("Starting…")) }
		case s.round:
			c, dt := "", ""
			if clockValid(now) {
				c, dt = cfg.Texts(now)
			}
			h := s.homeNow()
			text = c + "\n" + dt + "\n" + h.Network + "\n" + h.Address + "\n" + strconv.Itoa(h.Remote)
			draw = func() error { return show(RoundHome(c, dt, h)) }
		case moving.port != 0:
			name := settings.ComputerName(sw.Names, moving.port)
			text = "moving\n" + name
			draw = func() error { return show(ToPanel(Moving(name))) }
		case pk.open && sw.Present:
			ports := make([]Port, len(sw.Ports))
			for i, p := range sw.Ports {
				ports[i] = Port{Name: sw.Names[p.Port-1], Selected: p.Port == sw.Port, HDMI: p.HDMI, USB: p.USB}
			}
			lock := pk.lock
			text = fmt.Sprintf("picker\n%+v %v", ports, lock)
			draw = func() error { return show(ToPanel(Picker(ports, lock))) }
		case !clockValid(now):
			text = "noclock"
			draw = func() error { return show(s.splashPage("Waiting for the time")) }
		default:
			c, dt := cfg.Texts(now)
			if locked {
				dt = strings.TrimPrefix(dt+" · Locked", " · ")
			}
			text = c + "\n" + dt
			draw = func() error { return show(ToPanel(Clock(c, dt))) }
		}
		text += "\n" + strconv.Itoa(cfg.Rotation)
		if text != lastText {
			if err := draw(); err != nil {
				if !failed {
					s.log.Printf("front display: %v", err)
				}
				failed = true
			} else {
				failed = false
				lastText = text
			}
		}
		level := cfg.Brightness
		if clockValid(now) && prompt == "" {
			level = cfg.LevelAt(now)
		}
		if (prompt != "" || msg != nil || page != nil || progress != nil || pk.open || moving.port != 0) && level < 50 { // readable even while dimmed or off
			level = 50
		}
		var offIn time.Duration
		if s.round {
			var off bool
			// What waits for the owner is always visible.
			off, offIn = s.idle.update(time.Now(), time.Duration(cfg.OffAfter)*time.Second, prompt != "" || msg != nil || progress != nil)
			if off {
				level = 0
			}
		}
		if level != lastLevel && bl.set(level) == nil {
			lastLevel = level
		}
		// Wake at the next second or minute, or when poked.
		step := time.Minute
		if cfg.Seconds() || !s.ready.Load() || !clockValid(now) {
			step = time.Second
		}
		wait := now.Truncate(step).Add(step).Sub(time.Now().In(now.Location())) + 5*time.Millisecond
		if s.ctlPath != "" && wait > controllerCheckEvery {
			wait = controllerCheckEvery
		}
		if s.round && wait > homeEvery {
			wait = homeEvery // the network may have changed
		}
		if offIn > 0 {
			wait = min(wait, offIn)
		}
		if msg != nil {
			wait = min(wait, max(time.Until(msg.until), 0))
		}
		if pk.open {
			wait = min(wait, max(time.Until(pk.until), 0))
		}
		if moving.port != 0 {
			wait = 100 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		for again := false; !again; {
			select {
			case <-s.poke:
				again = true
			case <-timer.C:
				again = true
			case t := <-s.touches:
				if t.locks || s.locked.Load() || !cfg.TouchSwitch || !s.ready.Load() || moving.port != 0 || s.prompt.Load().(string) != "" {
					pk.down, pk.armed, pk.last = false, false, t.at
					continue
				}
				wasOpen := pk.open
				box := pk.touch(t, time.Duration(cfg.PickerSeconds)*time.Second)
				switch {
				case box == boxLock:
					pk.close()
					if err := s.guard.LockNow("on the device"); err != nil {
						s.log.Printf("front display: %v", err)
					}
				case box != 0:
					pk.close()
					if cur, err := settings.Switch(); err == nil && cur.Port != box {
						moving = pick{box, t.at}
						s.choose(box, t.at)
					}
				}
				again = pk.open != wasOpen
			}
		}
		timer.Stop()
	}
}

const pickGiveUp = 10 * time.Second // a switch takes a second or two

type backlight struct {
	path string
	max  int
}

func findBacklight() backlight {
	m, _ := filepath.Glob("/sys/class/backlight/*/max_brightness")
	if len(m) == 0 {
		return backlight{}
	}
	b, err := os.ReadFile(m[0])
	if err != nil {
		return backlight{}
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return backlight{path: filepath.Join(filepath.Dir(m[0]), "brightness"), max: n}
}

// set the backlight to pct percent (0 = off; otherwise at least the lowest
// visible step).
func (b backlight) set(pct int) error {
	if b.path == "" || b.max <= 0 {
		return nil
	}
	v := 0
	if pct > 0 {
		v = max(1, (b.max*pct+50)/100)
	}
	return os.WriteFile(b.path, []byte(strconv.Itoa(v)), 0)
}
