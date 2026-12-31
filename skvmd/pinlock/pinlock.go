// SPDX-License-Identifier: GPL-2.0-only

// Package pinlock locks the RM4PE for people at the device: until the PIN
// is typed on the front screen, the front button changes nothing, and the
// keyboard, mouse and monitor plugged into the KVM are off. It doesn't
// change what the web page can do.
//
// The monitor output can't be off while someone watches remotely (the
// capture would stop too), so during a remote session a locked device
// still shows the computer's screen there.
//
// Once unlocked, a touch opens the list of computers if the owner turned
// that on (skvmd/screen/picker.go).
//
// It starts locked. The web service can ask to lock and to change the
// PIN, but turning the lock on, changing the PIN and turning the lock off
// need the PIN typed on the device.
package pinlock

import (
	"fmt"
	"image"
	"log"
	"strings"
	"sync"
	"time"

	"skvmd/screen"
	"skvmd/settings"
)

const (
	// Lease is how long one report of a viewer counts (Viewers).
	Lease = 6 * time.Second
	// linger: a page that is reloaded doesn't make the monitor come and go.
	linger = 2 * time.Second

	tick      = 250 * time.Millisecond
	highlight = time.Second // a touched key is lit until the finger lifts, at most this long
	// The keypad closes this long after the last touch: longer than firstWait,
	// so the digits come back while someone looks at the countdown.
	entryStays = 40 * time.Second
	menuStays  = 10 * time.Second
	noteStays  = 4 * time.Second
	warnBefore = time.Minute // at most; half the idle time if that is less

	freeTries = 3 // wrong tries before each next one has to wait
	firstWait = 30 * time.Second
	maxWait   = 15 * time.Minute
)

// wait is how long to wait after so many wrong tries in a row.
func wait(fails int) time.Duration {
	if fails < freeTries {
		return 0
	}
	d := firstWait
	for range fails - freeTries {
		if d *= 2; d >= maxWait {
			return maxWait
		}
	}
	return d
}

// Change is a change of the lock that waits for the PIN on the device.
type Change struct {
	Title   string      // shown above the keypad until the first digit
	NewHash string      // the new PIN, to be typed; "" when turning it off
	Waiting func() bool // still wanted (skvmd/confirm)
	Approve func()      // the PIN was right
	Cancel  func()      // cancelled on the device
}

type view int

const (
	viewNone view = iota
	viewUnlock
	viewMenu
	viewChange
)

const (
	keyLock  = "Lock now"
	keyClose = "Close"
	keyStop  = "Cancel"
)

// Lock is the lock's state. The functions are set before Start.
type Lock struct {
	Save      func(settings.PINLock) error
	SaveFails func(int) error
	Ports     func(usb, monitor bool) error    // turns the local ports on or off
	Page      func(id string, img *image.RGBA) // shows a page on the front screen, nil for none
	Shown     func(locked bool)                // the front screen's mark for a locked device
	Event     func(event, detail string)       // audit log
	// Order gives the order of the digits each time the keypad is shown.
	Order func() string
	// CanPick reports whether a touch may choose a computer, and OpenPicker
	// shows the list after the right PIN.
	CanPick    func() bool
	OpenPicker func()
	Log        *log.Logger

	now     func() time.Time
	matches func(hash, pin string) bool

	mu      sync.Mutex
	cfg     settings.PINLock
	locked  bool
	last    time.Time // the last touch or press of the button
	fails   int
	blocked time.Time // no tries until then

	view      view
	gen       int // counts views, to notice a change during a PIN check
	touched   time.Time
	entered   string
	order     string // of the digits
	active    string // the key touched last
	note      string
	noteUntil time.Time
	change    *Change
	current   bool // change: the current PIN was right, now the new one

	viewer      bool
	viewerUntil time.Time

	portsKnown, portsFailed bool
	usb, monitor            bool
	pageID                  string
}

// New returns a lock with a saved setting and number of wrong tries. If
// there is a PIN it is locked.
func New(cfg settings.PINLock, fails int) *Lock {
	return &Lock{cfg: cfg, fails: fails, locked: cfg.On(), now: time.Now, matches: settings.PINMatches,
		Order:   func() string { return screen.InOrder },
		CanPick: func() bool { return false }, OpenPicker: func() {}}
}

// Start sets the ports and keeps the lock running.
func (l *Lock) Start() {
	l.mu.Lock()
	l.last = l.now()
	l.blocked = l.now().Add(wait(l.fails)) // a restart doesn't end the wait
	l.mu.Unlock()
	l.Shown(l.Locked())
	l.Tick()
	go func() {
		for range time.Tick(tick) {
			l.Tick()
		}
	}()
}

// Locked reports whether people at the device are locked out.
func (l *Lock) Locked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.locked
}

// Status is the lock for the web page.
type Status struct {
	Present bool `json:"present"`
	On      bool `json:"on"`
	Locked  bool `json:"locked"`
	Timeout int  `json:"timeout"` // minutes, 0 = never
}

func (l *Lock) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Status{Present: true, On: l.cfg.On(), Locked: l.locked, Timeout: l.cfg.Timeout}
}

// On reports whether there is a PIN.
func (l *Lock) On() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.On()
}

// Activity: the button was pressed, so someone is at the device.
func (l *Lock) Activity() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = l.now()
}

// LockNow locks the device if it has a PIN; how is for the audit log.
func (l *Lock) LockNow(how string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.cfg.On() {
		return fmt.Errorf("the PIN lock is off")
	}
	l.lock(how)
	l.update()
	return nil
}

func (l *Lock) lock(how string) {
	if l.locked {
		return
	}
	l.locked = true
	l.open(viewNone)
	l.Shown(true)
	l.Event("local_locked", how)
}

// SetTimeout sets the minutes without a touch until it locks, 0 for never.
func (l *Lock) SetTimeout(min int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cfg := l.cfg
	cfg.Timeout = min
	if err := l.Save(cfg); err != nil { // checks it
		return err
	}
	l.cfg = cfg
	return nil
}

// SetHash turns the lock on or changes the PIN, or turns the lock off with
// "". Only for changes that the PIN on the device approved.
func (l *Lock) SetHash(hash string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cfg := l.cfg
	cfg.Hash = hash
	if err := l.Save(cfg); err != nil {
		return err
	}
	l.cfg = cfg
	if hash == "" && l.locked {
		l.locked = false
		l.Shown(false)
	}
	l.last = l.now()
	l.update()
	return nil
}

// Ask shows a change on the device; it replaces one that waits. While the
// device is locked, it has to be unlocked first: a PIN typed to unlock it
// must not approve something else.
func (l *Lock) Ask(c Change) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.view == viewChange {
		l.open(viewNone)
	}
	l.change, l.current = &c, false
	l.update()
}

// Viewers says whether someone watches remotely.
func (l *Lock) Viewers(on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch now := l.now(); {
	case on:
		l.viewerUntil = now.Add(Lease)
	case l.viewer:
		l.viewerUntil = now.Add(linger)
	}
	l.viewer = on
	l.setPorts()
}

// Tick does what is due.
func (l *Lock) Tick() {
	var waiting func() bool
	l.mu.Lock()
	if l.change != nil {
		waiting = l.change.Waiting
	}
	c := l.change
	l.mu.Unlock()
	gone := waiting != nil && !waiting() // may take the confirmer's lock: not under ours

	l.mu.Lock()
	defer l.mu.Unlock()
	if gone && l.change == c {
		l.change = nil
		if l.view == viewChange {
			l.open(viewNone)
		}
	}
	l.update()
}

// left is the time until the device locks by itself; ok is false if it won't.
func (l *Lock) left() (d time.Duration, ok bool) {
	if !l.cfg.On() || l.locked || l.cfg.Timeout == 0 {
		return 0, false
	}
	return l.last.Add(time.Duration(l.cfg.Timeout) * time.Minute).Sub(l.now()), true
}

// warning is the time left if the device is about to lock.
func (l *Lock) warning() (time.Duration, bool) {
	d, ok := l.left()
	return d, ok && d <= min(warnBefore, time.Duration(l.cfg.Timeout)*time.Minute/2)
}

func (l *Lock) open(v view) {
	l.view, l.entered, l.active, l.note, l.order = v, "", "", "", l.Order()
	l.touched = l.now()
	l.gen++
}

// update moves to the view that is due and shows it, and sets the ports.
func (l *Lock) update() {
	now := l.now()
	if d, ok := l.left(); ok && d <= 0 {
		l.lock(fmt.Sprintf("no touch for %d minutes", l.cfg.Timeout))
	}
	idle := now.Sub(l.touched)
	switch {
	case l.view == viewUnlock && idle >= entryStays, l.view == viewMenu && idle >= menuStays:
		l.open(viewNone)
	}
	if l.change != nil && !l.locked && l.view != viewChange {
		l.open(viewChange)
	}
	if idle >= highlight {
		l.active = ""
	}
	if !now.Before(l.noteUntil) {
		l.note = ""
	}
	l.setPorts()
	l.show()
}

func (l *Lock) setPorts() {
	usb := !l.locked
	monitor := !l.locked || l.now().Before(l.viewerUntil)
	if l.portsKnown && usb == l.usb && monitor == l.monitor {
		return
	}
	if err := l.Ports(usb, monitor); err != nil {
		if !l.portsFailed {
			l.Log.Printf("local keyboard, mouse and monitor: %v", err)
		}
		l.portsFailed, l.portsKnown = true, false // again at the next tick
		return
	}
	l.portsFailed, l.portsKnown, l.usb, l.monitor = false, true, usb, monitor
}

func seconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// checksPIN: the keypad waits for the PIN in use, not for a new one.
func (l *Lock) checksPIN() bool {
	return l.view == viewUnlock || l.view == viewChange && l.cfg.On() && !l.current
}

// mustWait is how long no PIN is taken after wrong ones, 0 if it is now. The
// digits are gone from the screen for that time.
func (l *Lock) mustWait() time.Duration {
	if !l.checksPIN() {
		return 0
	}
	return max(l.blocked.Sub(l.now()), 0)
}

func (l *Lock) sideKey() screen.Key {
	if l.view == viewChange {
		return screen.SideKey(keyStop)
	}
	return screen.SideKey(keyClose)
}

func (l *Lock) keys() []screen.Key {
	if l.mustWait() > 0 {
		return []screen.Key{l.sideKey()}
	}
	switch l.view {
	case viewUnlock:
		return screen.KeypadKeys(l.order, keyClose)
	case viewChange:
		return screen.KeypadKeys(l.order, keyStop)
	case viewMenu:
		return screen.RowKeys(keyLock, keyClose)
	}
	return nil
}

func (l *Lock) text() string {
	if l.view == viewMenu {
		if l.cfg.Timeout == 0 {
			return "Unlocked"
		}
		return fmt.Sprintf("Unlocked. Locks after %d min without a touch.", l.cfg.Timeout)
	}
	switch {
	case l.note != "":
		return l.note
	case l.entered != "":
		return strings.TrimSpace(strings.Repeat("● ", len(l.entered)))
	case l.view == viewUnlock:
		return "Locked. Type the PIN, then OK"
	case l.checksPIN():
		return l.change.Title + ": type the current PIN"
	}
	return l.change.Title + ": type the new PIN"
}

func (l *Lock) show() {
	id, draw := "", func() *image.RGBA { return nil }
	if d := l.mustWait(); d > 0 {
		s := seconds(d)
		left := fmt.Sprintf("%d:%02d", s/60, s%60)
		id = fmt.Sprintf("wait %d\n%s", l.view, left)
		draw = func() *image.RGBA { return screen.Waiting("Too many wrong PINs. Try again in", left, l.sideKey()) }
	} else if d, warn := l.warning(); l.view != viewNone {
		text, active := l.text(), l.active
		id = fmt.Sprintf("%d\n%s\n%s\n%s", l.view, text, active, l.order)
		draw = func() *image.RGBA { return screen.Keypad(text, l.keys(), active) }
	} else if warn {
		title := fmt.Sprintf("Locking in %d s", seconds(d))
		id = title
		draw = func() *image.RGBA { return screen.Message(title, "Touch the screen to stay unlocked.") }
	}
	if id != l.pageID {
		l.pageID = id
		l.Page(id, draw())
	}
}

// Tap is a touch at p on the landscape page. Only one at a time. It reports
// false for a touch that is for the list of computers.
func (l *Lock) Tap(p image.Point) bool {
	canPick := l.CanPick()
	l.mu.Lock()
	_, warned := l.warning()
	now := l.now()
	l.last, l.touched = now, now
	var after func()
	mine := true
	switch l.view {
	case viewNone:
		switch {
		case l.locked:
			l.open(viewUnlock)
		case warned: // it only stays unlocked
		case canPick:
			mine = false
		case l.cfg.On():
			l.open(viewMenu)
		}
	case viewMenu:
		switch l.active = screen.KeyAt(l.keys(), p); l.active {
		case keyLock:
			l.lock("on the device")
		case keyClose:
			l.open(viewNone)
		}
	default:
		l.active = screen.KeyAt(l.keys(), p)
		after = l.key(l.active)
	}
	l.update()
	l.mu.Unlock()
	if after != nil {
		after()
	}
	return mine
}

// Lift is the end of a touch that Tap took.
func (l *Lock) Lift() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = ""
	l.show()
}

// key handles a key of the keypad. What it returns runs without l.mu held.
func (l *Lock) key(k string) (after func()) {
	switch k {
	case "":
		return nil
	case keyClose:
		l.open(viewNone)
		return nil
	case keyStop:
		c := l.change
		l.change = nil
		l.open(viewNone)
		return c.Cancel
	}
	if l.mustWait() > 0 { // a digit touched just before
		return nil
	}
	l.note = ""
	switch k {
	case "Del":
		if l.entered != "" {
			l.entered = l.entered[:len(l.entered)-1]
		}
	case "OK":
		if len(l.entered) < settings.MinPIN {
			l.say(fmt.Sprintf("The PIN has at least %d digits", settings.MinPIN))
			return nil
		}
		return l.submit()
	default:
		if len(l.entered) < settings.MaxPIN {
			l.entered += k
		}
	}
	return nil
}

func (l *Lock) say(note string) { l.note, l.noteUntil = note, l.now().Add(noteStays) }

// submit checks what was typed; the check is slow, so it runs without l.mu.
func (l *Lock) submit() (after func()) {
	pin, gen, change := l.entered, l.gen, l.change
	l.entered = ""
	defer func() { l.order = l.Order() }() // new places for the next try
	if !l.checksPIN() {
		hash := change.NewHash
		return func() {
			ok := l.matches(hash, pin)
			l.mu.Lock()
			if l.gen != gen || l.change != change {
				l.mu.Unlock()
				return
			}
			if !ok {
				l.say("That isn't the new PIN from the web page")
				l.update()
				l.mu.Unlock()
				return
			}
			l.change = nil
			l.open(viewNone)
			l.mu.Unlock()
			change.Approve()
		}
	}
	// Count the try as wrong before checking it, so that cutting the power
	// in time doesn't make it free.
	l.setFails(l.fails + 1)
	hash := l.cfg.Hash
	return func() {
		ok := l.matches(hash, pin)
		l.mu.Lock()
		if !ok {
			l.Event("local_pin_wrong", fmt.Sprintf("%d in a row", l.fails))
			l.blocked = l.now().Add(wait(l.fails))
			l.say("Wrong PIN")
			l.update()
			l.mu.Unlock()
			return
		}
		l.setFails(0)
		if l.gen != gen { // locked, closed or replaced meanwhile
			l.mu.Unlock()
			return
		}
		approve := func() {}
		switch {
		case l.view == viewUnlock:
			l.locked = false
			l.open(viewNone)
			l.Shown(false)
			l.Event("local_unlocked", "PIN typed on the device")
			if l.change == nil && l.CanPick() {
				approve = l.OpenPicker
			}
		case change.NewHash != "":
			l.current = true
			l.open(viewChange)
		default:
			l.change = nil
			l.open(viewNone)
			approve = change.Approve
		}
		l.update()
		l.mu.Unlock()
		approve()
	}
}

func (l *Lock) setFails(n int) {
	l.fails = n
	if err := l.SaveFails(n); err != nil {
		l.Log.Printf("PIN lock: %v", err)
	}
}
