// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// Front display (RM4PE): a 640×172 screen that shows the date and time. The
// setting holds the formats and the backlight level, with periods of the day
// at other levels (dimmed at night, or off), and whether touching it switches
// computers.
//
//	/data/screen.json   ScreenConfig
var (
	screenFile  = "/data/screen.json"
	screenGlobs = []string{
		"/sys/class/drm/card*-DSI-*",
		"/sys/class/drm/card*-Unknown-*", // RMQ1: the picture the boot loader set up (simpledrm)
	}
)

// DimPeriod sets the backlight to Level (percent, 0 = off) from From to To
// (HH:MM, local time; To before From runs past midnight).
type DimPeriod struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Level int    `json:"level"`
}

// ScreenConfig is the front display setting.
type ScreenConfig struct {
	TimeFormat string      `json:"time_format"`
	DateFormat string      `json:"date_format"`
	Brightness int         `json:"brightness"` // percent, 0 = off
	Dim        []DimPeriod `json:"dim"`
	Rotation   int         `json:"rotation,omitempty"`  // RMQ1: degrees clockwise, one of Rotations
	OffAfter   int         `json:"off_after,omitempty"` // RMQ1: seconds without a touch until the screen turns off, one of ScreenTimeouts
	// TouchSwitch lets someone at the device pick the computer on the front
	// display (skvmd/screen/picker.go). Off unless the owner turns it on.
	TouchSwitch bool `json:"touch_switch"`
	// ScramblePIN puts the digits of the PIN lock's keypad in a new order each
	// time (skvmd/pinlock).
	ScramblePIN bool `json:"scramble_pin"`
	// PickerSeconds is how long the computers stay on the display after the
	// last touch, 0 (as in older files) for the default.
	PickerSeconds int `json:"picker_seconds"`
}

// Limits and default of those times.
const (
	DefaultPickerSeconds = 8
	MinPickerSeconds     = 3
	MaxPickerSeconds     = 60
)

// ScreenTimeouts are the choices for OffAfter, in the order the touch screen
// steps through them; 0 is never.
var ScreenTimeouts = []int{30, 60, 120, 300, 600, 1800, 0}

// TimeoutText is one of ScreenTimeouts in words.
func TimeoutText(seconds int) string {
	switch {
	case seconds == 0:
		return "Never"
	case seconds < 60:
		return fmt.Sprintf("%d seconds", seconds)
	case seconds == 60:
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", seconds/60)
}

// Rotations are the ways round the RMQ1's picture can be.
var Rotations = []int{0, 90, 180, 270}

// FormatChoice is a time or date format the page offers; Example is how it
// shows 14:05:09 on Friday, 4 December 2026.
type FormatChoice struct {
	ID      string `json:"id"`
	Example string `json:"example"`
	layout  string
}

var TimeFormats = []FormatChoice{
	{"24h", "14:05", "15:04"},
	{"24h-seconds", "14:05:09", "15:04:05"},
	{"12h", "2:05 PM", "3:04 PM"},
	{"12h-seconds", "2:05:09 PM", "3:04:05 PM"},
}

var DateFormats = []FormatChoice{
	{"weekday-day-month", "Friday, 4 December 2026", "Monday, 2 January 2006"},
	{"weekday-month-day", "Friday, December 4, 2026", "Monday, January 2, 2006"},
	{"short-day-month", "Fri, 4 Dec 2026", "Mon, 2 Jan 2006"},
	{"short-month-day", "Fri, Dec 4, 2026", "Mon, Jan 2, 2006"},
	{"iso", "2026-12-04", "2006-01-02"},
	{"dmy", "04/12/2026", "02/01/2006"},
	{"dmy-dots", "04.12.2026", "02.01.2006"},
	{"mdy", "12/04/2026", "01/02/2006"},
	{"none", "(no date)", ""},
}

// MaxDimPeriods limits the schedule.
const MaxDimPeriods = 8

// DefaultScreen is the setting before the owner changes it.
func DefaultScreen() ScreenConfig {
	return ScreenConfig{TimeFormat: "24h", DateFormat: "weekday-day-month", Brightness: 80, Dim: []DimPeriod{},
		PickerSeconds: DefaultPickerSeconds}
}

func findFormat(list []FormatChoice, id string) (FormatChoice, bool) {
	for _, f := range list {
		if f.ID == id {
			return f, true
		}
	}
	return FormatChoice{}, false
}

var hhmmRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func minutes(hhmm string) int {
	h, _ := strconv.Atoi(hhmm[:2])
	m, _ := strconv.Atoi(hhmm[3:])
	return h*60 + m
}

// Validate checks the setting.
func (c ScreenConfig) Validate() error {
	if _, ok := findFormat(TimeFormats, c.TimeFormat); !ok {
		return fmt.Errorf("unknown time format %q", c.TimeFormat)
	}
	if _, ok := findFormat(DateFormats, c.DateFormat); !ok {
		return fmt.Errorf("unknown date format %q", c.DateFormat)
	}
	if c.Brightness < 0 || c.Brightness > 100 {
		return errors.New("brightness must be 0 to 100%")
	}
	if c.PickerSeconds != 0 && (c.PickerSeconds < MinPickerSeconds || c.PickerSeconds > MaxPickerSeconds) {
		return fmt.Errorf("the computers can stay on the display for %d to %d seconds", MinPickerSeconds, MaxPickerSeconds)
	}
	if !slices.Contains(Rotations, c.Rotation) {
		return errors.New("rotation must be 0, 90, 180 or 270 degrees")
	}
	if !slices.Contains(ScreenTimeouts, c.OffAfter) {
		return errors.New("unknown time until the screen turns off")
	}
	if len(c.Dim) > MaxDimPeriods {
		return fmt.Errorf("at most %d dimming periods", MaxDimPeriods)
	}
	for i, p := range c.Dim {
		if !hhmmRE.MatchString(p.From) || !hhmmRE.MatchString(p.To) {
			return fmt.Errorf("period %d: times must be HH:MM (00:00 to 23:59)", i+1)
		}
		if p.From == p.To {
			return fmt.Errorf("period %d: start and end are the same", i+1)
		}
		if p.Level < 0 || p.Level > 100 {
			return fmt.Errorf("period %d: level must be 0 to 100%%", i+1)
		}
	}
	return nil
}

// Texts formats t for the screen; the date is "" with the "none" format.
func (c ScreenConfig) Texts(t time.Time) (clock, date string) {
	tf, ok := findFormat(TimeFormats, c.TimeFormat)
	if !ok {
		tf = TimeFormats[0]
	}
	df, ok := findFormat(DateFormats, c.DateFormat)
	if !ok {
		df = DateFormats[0]
	}
	clock = t.Format(tf.layout)
	if df.layout != "" {
		date = t.Format(df.layout)
	}
	return clock, date
}

// Seconds reports whether the time format shows seconds.
func (c ScreenConfig) Seconds() bool {
	return c.TimeFormat == "24h-seconds" || c.TimeFormat == "12h-seconds"
}

// LevelAt is the backlight level (percent) at local time t: the first
// period that covers t, else Brightness.
func (c ScreenConfig) LevelAt(t time.Time) int {
	now := t.Hour()*60 + t.Minute()
	for _, p := range c.Dim {
		from, to := minutes(p.From), minutes(p.To)
		if (from < to && now >= from && now < to) || (from > to && (now >= from || now < to)) {
			return p.Level
		}
	}
	return c.Brightness
}

// ScreenPresent reports whether the device has a front display.
func ScreenPresent() bool {
	var m []string
	for _, g := range screenGlobs {
		l, _ := filepath.Glob(g)
		m = append(m, l...)
	}
	return len(m) > 0
}

// Screen reads the setting (the default if unset or unreadable).
func Screen() ScreenConfig {
	c := DefaultScreen()
	b, err := os.ReadFile(screenFile)
	if err != nil {
		return c
	}
	var s ScreenConfig
	if json.Unmarshal(b, &s) != nil || s.Validate() != nil {
		return c
	}
	if s.Dim == nil {
		s.Dim = []DimPeriod{}
	}
	if s.PickerSeconds == 0 {
		s.PickerSeconds = DefaultPickerSeconds
	}
	return s
}

// SetScreen saves the setting.
func SetScreen(c ScreenConfig) error {
	if c.Dim == nil {
		c.Dim = []DimPeriod{}
	}
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return writeAtomic(screenFile, append(b, '\n'), 0o600)
}

// SetScreenRotation changes only the rotation.
func SetScreenRotation(deg int) error {
	c := Screen()
	c.Rotation = deg
	return SetScreen(c)
}

// SetScreenOffAfter changes only the time until the screen turns off.
func SetScreenOffAfter(seconds int) error {
	c := Screen()
	c.OffAfter = seconds
	return SetScreen(c)
}

// Location is the device's time zone for display (UTC if it can't be read).
func Location() *time.Location {
	tz := Timezone()
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	return time.UTC
}
