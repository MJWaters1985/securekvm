// SPDX-License-Identifier: GPL-2.0-only

// Package viewer keeps the viewer's shared settings: the owner's key
// combinations, the keyboard layout for pasted text, the video quality,
// which computers are kept awake or get a relative mouse, and the MAC
// addresses for Wake-on-LAN. They live in one file in skvmd's own state
// directory, so the root helper is not involved, and a settings reset
// deletes them.
package viewer

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"skvmd/hid"
	"skvmd/wol"
)

const (
	Ports        = 4  // ports of the RM4PE's switch
	MaxName      = 24 // characters in a shortcut name
	MaxShortcuts = 30

	maxFile = 64 << 10
)

// Shortcut is a key combination: HID usages, pressed in order.
type Shortcut struct {
	Name string `json:"name"`
	Keys []int  `json:"keys"`
}

// Config is the saved settings.
type Config struct {
	// PortNames is what versions up to v0.1.2-48 kept here. The names are in
	// settings.SwitchNames now; these are only read, to move them there.
	PortNames  []string   `json:"port_names,omitempty"`
	NamesMoved bool       `json:"names_moved,omitempty"`
	Shortcuts  []Shortcut `json:"shortcuts"`
	Layout     string     `json:"layout"`
	Quality    string     `json:"quality"`
	KeepAwake  []bool     `json:"keep_awake"` // one per port
	Relative   []bool     `json:"relative_mouse"`
	WakeMACs   []string   `json:"wake_macs"` // one per port, "" for none
}

// Quality is a choice of video bitrate, as a share of the service's own.
type Quality struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Mbps    float64 `json:"mbps"` // at 1080p60
	percent int
}

// DefaultQuality is the service's own bitrate.
const DefaultQuality = "high"

var qualities = []Quality{
	{ID: "low", Name: "Low", percent: 25},
	{ID: "medium", Name: "Medium", percent: 50},
	{ID: DefaultQuality, Name: "High", percent: 100},
	{ID: "best", Name: "Best", percent: 167},
}

// Qualities lists the choices for a service bitrate of base bits per second.
func Qualities(base int) []Quality {
	out := make([]Quality, len(qualities))
	for i, q := range qualities {
		q.Mbps = float64((base/1000*q.percent/100+50)/100) / 10
		out[i] = q
	}
	return out
}

func findQuality(id string) (Quality, bool) {
	for _, q := range qualities {
		if q.ID == id {
			return q, true
		}
	}
	return Quality{}, false
}

// Default is the setting before the owner changes anything.
func Default() Config {
	return Config{Shortcuts: []Shortcut{},
		Layout: hid.DefaultLayout, Quality: DefaultQuality, KeepAwake: make([]bool, Ports),
		Relative: make([]bool, Ports), WakeMACs: make([]string, Ports)}
}

func checkName(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("names must be valid text")
	}
	if utf8.RuneCountInString(s) > MaxName {
		return fmt.Errorf("names can have at most %d characters", MaxName)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) { // also rejects control and direction characters
			return errors.New("names can't contain control characters")
		}
	}
	return nil
}

// Validate checks the setting.
func (c Config) Validate() error {
	if len(c.KeepAwake) != Ports {
		return fmt.Errorf("%d keep-awake settings are needed", Ports)
	}
	if len(c.Relative) != Ports {
		return fmt.Errorf("%d mouse settings are needed", Ports)
	}
	if len(c.WakeMACs) != Ports {
		return fmt.Errorf("%d MAC addresses are needed", Ports)
	}
	for i, m := range c.WakeMACs {
		if n, err := wol.ParseMAC(m); err != nil || n != m {
			return fmt.Errorf("computer %d: %w", i+1, wol.ErrAddress)
		}
	}
	if len(c.Shortcuts) > MaxShortcuts {
		return fmt.Errorf("at most %d shortcuts", MaxShortcuts)
	}
	seen := map[string]bool{}
	for _, s := range c.Shortcuts {
		if s.Name == "" {
			return errors.New("a shortcut needs a name")
		}
		if err := checkName(s.Name); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("there are two shortcuts called %q", s.Name)
		}
		seen[s.Name] = true
		usages := make([]byte, 0, len(s.Keys))
		for _, k := range s.Keys {
			if k < 0 || k > 0xff {
				return errors.New("bad key")
			}
			usages = append(usages, byte(k))
		}
		if err := hid.ValidCombo(usages); err != nil {
			return fmt.Errorf("shortcut %q: %w", s.Name, err)
		}
	}
	if !hid.ValidLayout(c.Layout) {
		return hid.ErrLayout
	}
	if _, ok := findQuality(c.Quality); !ok {
		return errors.New("unknown video quality")
	}
	return nil
}

// Change holds the parts to change; nil leaves a part as it is.
type Change struct {
	Shortcuts *[]Shortcut `json:"shortcuts"`
	Layout    *string     `json:"layout"`
	Quality   *string     `json:"quality"`
	KeepAwake *[]bool     `json:"keep_awake"`
	Relative  *[]bool     `json:"relative_mouse"`
	WakeMACs  *[]string   `json:"wake_macs"`
}

// Store is safe for concurrent use.
type Store struct {
	path string

	mu  sync.Mutex
	cfg Config
}

// Open reads the settings in dir. A missing file means the defaults, and so
// does one that can't be used: these settings must never keep skvmd from
// starting.
func Open(dir string, logger *log.Logger) *Store {
	s := &Store{path: filepath.Join(dir, "viewer.json"), cfg: Default()}
	c, err := read(s.path)
	switch {
	case err == nil:
		s.cfg = c
	case !errors.Is(err, os.ErrNotExist):
		logger.Printf("viewer settings: %v (using the defaults)", err)
	}
	return s
}

func read(path string) (Config, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Config{}, err
	}
	if st.Size() > maxFile {
		return Config{}, fmt.Errorf("%s is too large", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	c := Default()
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, err
	}
	return c.copy(), c.Validate()
}

// copy shares no memory with c, and has no nil lists (null in JSON).
func (c Config) copy() Config {
	c.PortNames = append([]string(nil), c.PortNames...)
	c.KeepAwake = append([]bool{}, c.KeepAwake...)
	c.Relative = append([]bool{}, c.Relative...)
	c.WakeMACs = append([]string{}, c.WakeMACs...)
	sc := make([]Shortcut, len(c.Shortcuts))
	for i, s := range c.Shortcuts {
		sc[i] = Shortcut{Name: s.Name, Keys: append([]int{}, s.Keys...)}
	}
	c.Shortcuts = sc
	return c
}

// Get returns the settings.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg.copy()
	c.PortNames, c.NamesMoved = nil, false
	return c
}

// OldNames returns the names an older version kept here, nil if there are
// none or they were moved. The file keeps them, for a return to that version.
func (s *Store) OldNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.NamesMoved || !slices.ContainsFunc(s.cfg.PortNames, func(n string) bool { return n != "" }) {
		return nil
	}
	return append([]string(nil), s.cfg.PortNames...)
}

// NamesMoved makes OldNames return nothing from now on.
func (s *Store) NamesMoved() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg.copy()
	c.NamesMoved = true
	if err := write(s.path, c); err != nil {
		return &SaveError{err}
	}
	s.cfg = c
	return nil
}

// KeepAwake reports whether the computer on port is kept awake.
func (s *Store) KeepAwake(port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return port >= 1 && port <= len(s.cfg.KeepAwake) && s.cfg.KeepAwake[port-1]
}

// Relative reports whether the computer on port gets the relative mouse.
func (s *Store) Relative(port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return port >= 1 && port <= len(s.cfg.Relative) && s.cfg.Relative[port-1]
}

// AnyRelative reports whether any computer gets the relative mouse.
func (s *Store) AnyRelative() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.cfg.Relative, true)
}

// WakeMAC is the MAC address of the computer on port, "" if none is saved.
func (s *Store) WakeMAC(port int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if port < 1 || port > len(s.cfg.WakeMACs) {
		return ""
	}
	return s.cfg.WakeMACs[port-1]
}

// Bitrate is the chosen quality's bitrate for a service bitrate of base.
func (s *Store) Bitrate(base int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, _ := findQuality(s.cfg.Quality)
	return base / 100 * q.percent
}

// Update checks and saves a change. changed names the parts that differ
// from before, for the audit log and to restart the video.
func (s *Store) Update(ch Change) (changed []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg.copy()
	if ch.Shortcuts != nil {
		c.Shortcuts = nil
		for _, k := range *ch.Shortcuts {
			c.Shortcuts = append(c.Shortcuts, Shortcut{Name: strings.TrimSpace(k.Name), Keys: k.Keys})
		}
	}
	if ch.Layout != nil {
		c.Layout = *ch.Layout
	}
	if ch.Quality != nil {
		c.Quality = *ch.Quality
	}
	if ch.KeepAwake != nil {
		c.KeepAwake = *ch.KeepAwake
	}
	if ch.Relative != nil {
		c.Relative = *ch.Relative
	}
	if ch.WakeMACs != nil {
		c.WakeMACs = nil
		for _, m := range *ch.WakeMACs {
			if n, err := wol.ParseMAC(m); err == nil {
				m = n // else Validate refuses it
			}
			c.WakeMACs = append(c.WakeMACs, m)
		}
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c = c.copy()
	if !same(c.Shortcuts, s.cfg.Shortcuts) {
		changed = append(changed, "shortcuts")
	}
	if c.Layout != s.cfg.Layout {
		changed = append(changed, "layout")
	}
	if c.Quality != s.cfg.Quality {
		changed = append(changed, "quality")
	}
	if !same(c.KeepAwake, s.cfg.KeepAwake) {
		changed = append(changed, "keep awake")
	}
	if !same(c.Relative, s.cfg.Relative) {
		changed = append(changed, "relative mouse")
	}
	if !same(c.WakeMACs, s.cfg.WakeMACs) {
		changed = append(changed, "wake-on-lan")
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if err := write(s.path, c); err != nil {
		return nil, &SaveError{err}
	}
	s.cfg = c
	return changed, nil
}

// SaveError means the settings were fine but could not be stored.
type SaveError struct{ Err error }

func (e *SaveError) Error() string { return "saving the settings: " + e.Err.Error() }
func (e *SaveError) Unwrap() error { return e.Err }

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// write replaces the file in one step, so a power cut leaves the old or the
// new settings and never half a file.
func write(path string, c Config) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".viewer-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // nothing to remove after the rename
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
