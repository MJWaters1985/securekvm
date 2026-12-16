// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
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
	poke   chan struct{}
	ready  atomic.Bool
	prompt atomic.Value // string: a change waiting for the reset button
	log    *log.Logger

	ctlPath  string // the controller driver's status, "" if none
	ctlWoken bool   // the display was restarted to start the controller
	mu       sync.Mutex
	ctl      *Controller // last read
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
	s.prompt.Store("")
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

// Prompt shows a change waiting for the reset button ("" for none): the
// owner checks on the device itself what the press will confirm.
func (s *Screen) Prompt(summary string) {
	if s == nil {
		return
	}
	s.prompt.Store(summary)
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
		var (
			text string
			draw func() error
		)
		prompt := s.prompt.Load().(string)
		switch {
		case prompt != "":
			text = "confirm\n" + prompt
			draw = func() error { return d.Show(ToPanel(Confirm(prompt))) }
		case !s.ready.Load():
			text = "boot"
			draw = func() error { return d.Show(ToPanel(Splash("Starting…"))) }
		case !clockValid(now):
			text = "noclock"
			draw = func() error { return d.Show(ToPanel(Splash("Waiting for the time"))) }
		default:
			c, dt := cfg.Texts(now)
			text = c + "\n" + dt
			draw = func() error { return d.Show(ToPanel(Clock(c, dt))) }
		}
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
		if prompt != "" && level < 50 { // readable even while dimmed or off
			level = 50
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
