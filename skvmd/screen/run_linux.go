// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"fmt"
	"image"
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
// level and dimming periods.
type Screen struct {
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
}

// message is shown over everything else until its time is up.
type message struct {
	title, sub string
	until      time.Time
}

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
	s := &Screen{poke: make(chan struct{}, 1), log: logger, ctlPath: findController()}
	s.idle.active(time.Now())
	s.prompt.Store("")
	d.wait = true
	w, h := d.Size()
	s.round = w == RoundSize && h == RoundSize
	go s.run(d)
	return s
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
func (s *Screen) Message(title, sub string, d time.Duration) {
	if s == nil {
		return
	}
	if title == "" {
		s.msg.Store(nil)
	} else {
		s.msg.Store(&message{title, sub, time.Now().Add(d)})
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

func (s *Screen) messagePage(title, sub string) *image.RGBA {
	if s.round {
		return RoundMessage(title, sub)
	}
	return ToPanel(Message(title, sub))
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
func (s *Screen) checkController(d *Display) bool {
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

func (s *Screen) run(d *Display) {
	var (
		lastText  string
		lastLevel = -1
		bl        = findBacklight()
		failed    bool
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
		msg := s.msg.Load()
		page := s.page.Load()
		progress := s.progress.Load()
		locked := s.locked.Load()
		if msg != nil && !time.Now().Before(msg.until) {
			msg = nil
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
			draw = func() error { return show(s.messagePage(msg.title, msg.sub)) }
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
		if (prompt != "" || msg != nil || page != nil || progress != nil) && level < 50 { // readable even while dimmed or off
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
			wait = max(0, min(wait, time.Until(msg.until)))
		}
		select {
		case <-s.poke:
		case <-time.After(wait):
		}
	}
}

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
