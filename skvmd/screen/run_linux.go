// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	s := &Screen{poke: make(chan struct{}, 1), log: logger}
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

func (s *Screen) run(d *Display) {
	var (
		lastText  string
		lastLevel = -1
		bl        = findBacklight()
		failed    bool
	)
	for {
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
