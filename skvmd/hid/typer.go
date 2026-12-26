// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Typing pasted text: the device types it as keystrokes on a US keyboard
// layout, paced on the device so network delays cannot drop or reorder keys.

// MaxTypeLen is the most characters one paste may type.
const MaxTypeLen = 20000

const modShift = 0x02 // left shift in the report's modifier byte

type stroke struct{ mods, usage byte }

// usKeys maps the characters a US layout types to key strokes.
var usKeys = func() map[rune]stroke {
	m := map[rune]stroke{
		' ': {0, 0x2c}, '\n': {0, 0x28}, '\t': {0, 0x2b},
	}
	for i := 0; i < 26; i++ {
		m['a'+rune(i)] = stroke{0, 0x04 + byte(i)}
		m['A'+rune(i)] = stroke{modShift, 0x04 + byte(i)}
	}
	for i, c := range "1234567890" {
		m[c] = stroke{0, 0x1e + byte(i)}
	}
	for i, c := range "!@#$%^&*()" {
		m[c] = stroke{modShift, 0x1e + byte(i)}
	}
	for _, k := range []struct {
		plain, shifted rune
		usage          byte
	}{
		{'-', '_', 0x2d}, {'=', '+', 0x2e}, {'[', '{', 0x2f}, {']', '}', 0x30},
		{'\\', '|', 0x31}, {';', ':', 0x33}, {'\'', '"', 0x34}, {'`', '~', 0x35},
		{',', '<', 0x36}, {'.', '>', 0x37}, {'/', '?', 0x38},
	} {
		m[k.plain] = stroke{0, k.usage}
		m[k.shifted] = stroke{modShift, k.usage}
	}
	return m
}()

// NormalizeText turns CRLF and lone CR into LF.
func NormalizeText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// Unsupported lists the distinct characters in s that cannot be typed, in
// order of first appearance.
func Unsupported(s string) []string {
	seen := map[rune]bool{}
	var out []string
	for _, r := range s {
		if _, ok := usKeys[r]; !ok && !seen[r] {
			seen[r] = true
			out = append(out, describeRune(r))
		}
	}
	return out
}

func describeRune(r rune) string {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
		return fmt.Sprintf("U+%04X", r)
	}
	return string(r)
}

// Typing speeds: the pause after each press and each release.
const (
	typeDelayNormal = 8 * time.Millisecond
	typeDelaySlow   = 40 * time.Millisecond // BIOS setup screens, slow guests
	reportWait      = 500 * time.Millisecond
)

var errNotReading = errors.New("the managed computer is not reading keyboard input")

// typeReport sends a keyboard report and waits until the host has taken it:
// unlike live input, a typed keystroke must never be dropped. The live key
// state is left released.
func (d *Device) typeReport(ctx context.Context, mods byte, usage byte) error {
	var keys []byte
	if usage != 0 {
		keys = []byte{usage}
	}
	return d.sendReport(ctx, mods, keys)
}

// sendReport writes one keyboard report and waits for the host to take it.
// Once ctx is cancelled it writes nothing more: the check is under the lock,
// so a ReleaseAll after the cancel is the last report.
func (d *Device) sendReport(ctx context.Context, mods byte, keys []byte) error {
	r := KeyboardReport(mods, keys)
	deadline := time.Now().Add(reportWait)
	for {
		d.mu.Lock()
		if err := ctx.Err(); err != nil {
			d.mu.Unlock()
			return err
		}
		d.mods, d.keys = 0, nil
		fd := d.kbd
		var err error = syscall.EAGAIN
		if fd >= 0 { // suspended while virtual media re-binds: wait
			_, err = syscall.Write(fd, r)
		}
		d.mu.Unlock()
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.ESHUTDOWN) {
			return err
		}
		if time.Now().After(deadline) {
			return errNotReading
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// release lets go of all keys, also after a cancel. A report that arrives
// late types nothing.
func (d *Device) release() { _ = d.sendReport(context.Background(), 0, nil) }

// typeText types text (already checked with Unsupported), calling progress
// after each character.
func typeText(ctx context.Context, d *Device, text string, delay time.Duration, progress func(int)) (err error) {
	defer func() {
		if err != nil {
			d.release()
		}
	}()
	n := 0
	pause := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			return nil
		}
	}
	for _, r := range text {
		st, ok := usKeys[r]
		if !ok {
			return fmt.Errorf("cannot type %s", describeRune(r))
		}
		if st.mods != 0 { // modifier first, as a keyboard sends it
			if err := d.typeReport(ctx, st.mods, 0); err != nil {
				return err
			}
		}
		if err := d.typeReport(ctx, st.mods, st.usage); err != nil {
			return err
		}
		if err := pause(); err != nil {
			return err
		}
		if err := d.typeReport(ctx, 0, 0); err != nil {
			return err
		}
		n++
		progress(n)
		if err := pause(); err != nil {
			return err
		}
	}
	return nil
}

// Typer runs one paste at a time.
type Typer struct {
	dev *Device

	mu     sync.Mutex
	cancel context.CancelFunc // ends the current or last paste or combination
	st     TypeStatus
	combo  bool      // a key combination is being pressed
	stops  int       // calls of Stop without their Resume
	quiet  time.Time // nothing new starts before this
}

// TypeStatus reports the current or last paste.
type TypeStatus struct {
	Active    bool   `json:"active"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ErrBusy is returned while a paste is being typed or keys are pressed.
var ErrBusy = errors.New("the keyboard is busy typing")

// ErrSwitching is returned while the keyboard goes to another computer.
var ErrSwitching = errors.New("the keyboard is being connected to another computer, try again in a moment")

// freeLocked says whether something new may start. Caller holds t.mu.
func (t *Typer) freeLocked() error {
	switch {
	case t.stops > 0 || time.Now().Before(t.quiet):
		return ErrSwitching
	case t.st.Active || t.combo:
		return ErrBusy
	}
	return nil
}

// UnsupportedError lists characters that cannot be typed.
type UnsupportedError struct{ Chars []string }

func (e *UnsupportedError) Error() string {
	return "these characters can't be typed on a US keyboard layout: " + strings.Join(e.Chars, " ")
}

// NewTyper types on dev.
func NewTyper(dev *Device) *Typer { return &Typer{dev: dev} }

// Start checks text and begins typing it in the background. done is called
// once typing ends (finished, cancelled or failed).
func (t *Typer) Start(text string, slow bool, done func(TypeStatus)) (total int, err error) {
	text = NormalizeText(text)
	total = len([]rune(text))
	switch {
	case total == 0:
		return 0, errors.New("nothing to type")
	case total > MaxTypeLen:
		return 0, fmt.Errorf("text is too long: %d characters (at most %d)", total, MaxTypeLen)
	}
	if u := Unsupported(text); len(u) > 0 {
		if len(u) > 12 {
			u = append(u[:12], "…")
		}
		return 0, &UnsupportedError{Chars: u}
	}
	t.mu.Lock()
	if err := t.freeLocked(); err != nil {
		t.mu.Unlock()
		return 0, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.st = TypeStatus{Active: true, Total: total}
	t.mu.Unlock()

	delay := typeDelayNormal
	if slow {
		delay = typeDelaySlow
	}
	go func() {
		t.dev.ReleaseAll() // nothing held down from live input
		err := typeText(ctx, t.dev, text, delay, func(n int) {
			t.mu.Lock()
			t.st.Done = n
			t.mu.Unlock()
		})
		t.mu.Lock()
		t.st.Active = false
		switch {
		case errors.Is(err, context.Canceled):
			t.st.Cancelled = true
		case err != nil:
			t.st.Error = err.Error()
		}
		cancel()
		st := t.st
		t.mu.Unlock()
		if done != nil {
			done(st)
		}
	}()
	return total, nil
}

// MaxComboKeys is the most non-modifier keys one combination may hold.
const MaxComboKeys = 6

const comboHold = 80 * time.Millisecond

// ValidCombo checks a key combination: HID usages of keys (0x04-0x65) and
// modifiers (0xE0-0xE7), at least one, no repeats, at most MaxComboKeys keys.
func ValidCombo(usages []byte) error {
	if len(usages) == 0 {
		return errors.New("no keys given")
	}
	seen := map[byte]bool{}
	keys := 0
	for _, u := range usages {
		switch {
		case u >= 0xe0 && u <= 0xe7:
		case u >= 0x04 && u <= 0x65:
			keys++
		default:
			return fmt.Errorf("unsupported key usage 0x%02x", u)
		}
		if seen[u] {
			return errors.New("a key is repeated")
		}
		seen[u] = true
	}
	if keys > MaxComboKeys {
		return fmt.Errorf("at most %d keys besides modifiers", MaxComboKeys)
	}
	return nil
}

// pressCombo presses the usages in order, holds them briefly, then releases
// them in reverse order, one report per step, as a person would.
func pressCombo(ctx context.Context, d *Device, usages []byte, hold time.Duration) (err error) {
	if err := ValidCombo(usages); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			d.release()
		}
	}()
	var mods byte
	var keys []byte
	step := func() error { return d.sendReport(ctx, mods, keys) }
	set := func(u byte, down bool) {
		if u >= 0xe0 {
			bit := byte(1) << (u - 0xe0)
			if down {
				mods |= bit
			} else {
				mods &^= bit
			}
			return
		}
		if down {
			keys = append(keys, u)
		} else if i := indexOf(keys, u); i >= 0 {
			keys = append(keys[:i], keys[i+1:]...)
		}
	}
	for _, u := range usages {
		set(u, true)
		if err := step(); err != nil {
			return err
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(hold):
	}
	for i := len(usages) - 1; i >= 0; i-- {
		set(usages[i], false)
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// Combo presses a key combination (Ctrl+Alt+Delete and the like). It is
// refused while a paste is being typed, and cut short by Stop.
func (t *Typer) Combo(usages []byte) error {
	if err := ValidCombo(usages); err != nil {
		return err
	}
	t.mu.Lock()
	if err := t.freeLocked(); err != nil {
		t.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.combo = cancel, true
	t.mu.Unlock()
	defer func() {
		cancel()
		t.mu.Lock()
		t.combo = false
		t.mu.Unlock()
	}()
	t.dev.ReleaseAll()
	err := pressCombo(ctx, t.dev, usages, comboHold)
	if errors.Is(err, context.Canceled) { // only Stop does that
		return ErrSwitching
	}
	return err
}

// Cancel stops the current paste (no effect if none is running).
func (t *Typer) Cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Active && t.cancel != nil {
		t.cancel()
	}
}

// stopWait is how long Stop waits: longer than a keystroke or combination
// takes, short enough for a computer that doesn't read its keyboard.
const stopWait = 500 * time.Millisecond

// Stop ends a paste or combination, waits until its last key is up, and
// releases all keys and buttons. It is for the moment before the keyboard
// goes to another computer: the rest of the text, which may be a password,
// must not follow. Nothing new starts until Resume.
func (t *Typer) Stop() {
	t.mu.Lock()
	t.stops++
	if t.cancel != nil {
		t.cancel()
	}
	t.mu.Unlock()
	for end := time.Now().Add(stopWait); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		t.mu.Lock()
		busy := t.st.Active || t.combo
		t.mu.Unlock()
		if !busy {
			break
		}
	}
	t.dev.ReleaseAll()
}

// Resume ends a Stop: pastes and combinations may start again after d. It
// releases everything once more, so a key that arrived during the switch is
// not still held on the new computer.
func (t *Typer) Resume(d time.Duration) {
	t.dev.ReleaseAll()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stops--
	if q := time.Now().Add(d); q.After(t.quiet) {
		t.quiet = q
	}
}

// Live applies one message of a viewer's own keyboard or mouse. While the
// keyboard goes to another computer, and until the time given to Resume,
// it is dropped: it was meant for the computer the viewer still saw.
func (t *Typer) Live(m []byte) error {
	t.mu.Lock()
	hold := t.stops > 0 || time.Now().Before(t.quiet)
	t.mu.Unlock()
	if hold {
		return nil
	}
	return Dispatch(t.dev, m)
}

// Status returns the current or last paste's progress.
func (t *Typer) Status() TypeStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

// supportedChars lists every character the US layout types (for tests).
func supportedChars() []rune {
	out := make([]rune, 0, len(usKeys))
	for r := range usKeys {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
