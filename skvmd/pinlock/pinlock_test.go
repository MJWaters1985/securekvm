// SPDX-License-Identifier: GPL-2.0-only

package pinlock

import (
	"errors"
	"image"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"skvmd/screen"
	"skvmd/settings"
)

type fake struct {
	t        *testing.T
	l        *Lock
	now      time.Time
	saved    settings.PINLock
	fails    int
	usb, mon bool
	portErr  error
	page     string
	marked   bool
	events   []string
	during   func() // runs in the middle of a PIN check
}

// The hash of a PIN is "#" and the PIN here.
func newTest(t *testing.T, pin string, timeout, fails int) *fake {
	f := &fake{t: t, now: time.Unix(1_800_000_000, 0), fails: fails}
	if pin != "" {
		f.saved.Hash = "#" + pin
	}
	f.saved.Timeout = timeout
	f.start()
	return f
}

// start is a (re)start of the service with what was saved.
func (f *fake) start() {
	l := New(f.saved, f.fails)
	l.now = func() time.Time { return f.now }
	l.matches = func(hash, pin string) bool {
		if f.during != nil {
			f.during()
		}
		return hash == "#"+pin
	}
	l.Save = func(p settings.PINLock) error {
		if err := settings.CheckPINTimeout(p.Timeout); err != nil {
			return err
		}
		f.saved = p
		return nil
	}
	l.SaveFails = func(n int) error { f.fails = n; return nil }
	l.Ports = func(usb, mon bool) error {
		if f.portErr != nil {
			return f.portErr
		}
		f.usb, f.mon = usb, mon
		return nil
	}
	l.Page = func(id string, img *image.RGBA) {
		if (id == "") != (img == nil) {
			f.t.Errorf("page %q without its picture", id)
		}
		f.page = id
	}
	l.Shown = func(on bool) { f.marked = on }
	l.Event = func(ev, detail string) { f.events = append(f.events, ev) }
	l.Log = log.New(io.Discard, "", 0)
	l.last, l.blocked = f.now, f.now.Add(wait(f.fails))
	l.Shown(l.Locked())
	l.Tick()
	f.l = l
}

func (f *fake) after(d time.Duration) { f.now = f.now.Add(d); f.l.Tick() }

// key touches a key of what is shown.
func (f *fake) key(label string) {
	f.t.Helper()
	for _, k := range f.l.keys() {
		if k.Label == label {
			f.now = f.now.Add(100 * time.Millisecond)
			f.l.Tap(k.Rect.Min.Add(k.Rect.Size().Div(2)))
			return
		}
	}
	f.t.Fatalf("no key %q on %q", label, f.page)
}

func (f *fake) touch() { f.l.Tap(image.Pt(300, 90)) }

func (f *fake) pin(p string) {
	f.t.Helper()
	for _, d := range p {
		f.key(string(d))
	}
	f.key("OK")
}

func (f *fake) want(what string, locked, usb, mon bool) {
	f.t.Helper()
	if f.l.Locked() != locked || f.marked != locked || f.usb != usb || f.mon != mon {
		f.t.Fatalf("%s: locked %v (shown %v), usb %v, monitor %v; want %v, %v, %v", what, f.l.Locked(), f.marked, f.usb, f.mon, locked, usb, mon)
	}
}

func (f *fake) shows(what, text string) {
	f.t.Helper()
	if !strings.Contains(f.page, text) || text == "" && f.page != "" {
		f.t.Fatalf("%s: the screen shows %q, want %q", what, f.page, text)
	}
}

func TestOff(t *testing.T) {
	f := newTest(t, "", 5, 0)
	f.want("no PIN", false, true, true)
	f.touch()
	f.shows("a touch", "")
	f.after(time.Hour)
	f.want("no PIN, idle", false, true, true)
	if f.l.LockNow("x") == nil || f.l.Locked() {
		t.Error("locked without a PIN: nobody could unlock it")
	}
}

func TestUnlock(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.want("start", true, false, false)
	f.shows("start", "")
	f.touch()
	f.shows("a touch", "Type the PIN")
	f.pin("2581")
	f.want("wrong PIN", true, false, false)
	f.shows("wrong PIN", "Wrong PIN")
	f.key("2")
	f.key("1")
	f.key("Del")
	f.shows("two digits less one", "\n●\n")
	f.pin("580")
	f.want("right PIN", false, true, true)
	f.shows("right PIN", "")
	if f.fails != 0 {
		t.Error("wrong tries kept")
	}
	f.after(24 * time.Hour)
	f.want("no idle time", false, true, true)
	f.start()
	f.want("restart", true, false, false)
}

func TestScreenNeverShowsThePIN(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.touch()
	for _, d := range "2580" {
		f.key(string(d))
		text := strings.Split(f.page, "\n")[1]
		if strings.ContainsAny(text, "0123456789") {
			t.Fatalf("shows %q", text)
		}
	}
	for _, r := range "●·" {
		if _, ok := screen.CanShow(string(r)); !ok {
			t.Errorf("the font has no %q", r)
		}
	}
}

func TestWrongTriesWait(t *testing.T) {
	for _, c := range []struct {
		fails int
		want  time.Duration
	}{{0, 0}, {2, 0}, {3, 30 * time.Second}, {4, time.Minute}, {7, 8 * time.Minute}, {8, maxWait}, {1 << 30, maxWait}} {
		if got := wait(c.fails); got != c.want {
			t.Errorf("wait(%d) = %v, want %v", c.fails, got, c.want)
		}
	}
	f := newTest(t, "2580", 0, 0)
	f.touch()
	for range 3 {
		f.pin("1111")
	}
	f.shows("three wrong", "Try again in 30 s")
	f.pin("2580")
	f.want("right PIN too soon", true, false, false)
	// Neither a restart ends the wait, nor closing the keypad.
	f.start()
	f.touch()
	f.pin("2580")
	f.want("right PIN after a restart", true, false, false)
	f.key(keyClose)
	f.touch()
	f.shows("reopened", "Try again in")
	f.after(29500 * time.Millisecond) // the wait is over, the keypad still open
	f.pin("1111")
	f.shows("a fourth", "Try again in 60 s")
	f.after(61 * time.Second)
	f.touch()
	f.pin("2580")
	f.want("after the wait", false, true, true)
}

func TestTryCountsBeforeTheCheck(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.touch()
	f.during = func() {
		if f.fails != 1 {
			t.Errorf("%d tries saved during the check: a power cut makes it free", f.fails)
		}
	}
	f.pin("2580")
	f.want("right PIN", false, true, true)
}

func TestIdle(t *testing.T) {
	f := newTest(t, "2580", 5, 0)
	f.touch()
	f.pin("2580")
	f.after(3 * time.Minute)
	f.shows("three minutes", "")
	f.after(90 * time.Second)
	f.shows("nearly", "Locking in 30 s")
	f.touch()
	f.shows("touched", "")
	f.after(4 * time.Minute)
	f.l.Activity() // the button
	f.after(2 * time.Minute)
	f.want("after a press", false, true, true)
	f.after(3 * time.Minute)
	f.want("idle", true, false, false)
	f.shows("idle", "")
}

func TestLockNow(t *testing.T) {
	f := newTest(t, "2580", 5, 0)
	f.touch()
	f.pin("2580")
	f.touch()
	f.shows("a touch", "Unlocked. Locks after 5 min")
	f.key(keyLock)
	f.want("on the device", true, false, false)
	f.touch()
	f.pin("2580")
	if err := f.l.LockNow("web"); err != nil {
		t.Fatal(err)
	}
	f.want("from the web", true, false, false)
}

func TestLockedDuringACheck(t *testing.T) {
	f := newTest(t, "2580", 5, 0)
	f.touch()
	f.during = func() { f.l.mu.Lock(); f.l.open(viewNone); f.l.mu.Unlock() }
	f.pin("2580")
	f.want("closed meanwhile", true, false, false)
}

func TestMonitorDuringRemoteSession(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.l.Viewers(true)
	f.want("a viewer", true, false, true)
	f.after(Lease / 2)
	f.l.Viewers(true)
	f.after(Lease / 2)
	f.want("still", true, false, true)
	f.l.Viewers(false)
	f.after(linger)
	f.want("gone", true, false, false)
	f.l.Viewers(true)
	f.after(Lease)
	f.want("no more reports", true, false, false)
}

func TestPortsTriedAgain(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.touch()
	f.portErr = errors.New("no")
	f.pin("2580")
	f.want("failed", false, false, false)
	f.portErr = nil
	f.after(time.Second)
	f.want("tried again", false, true, true)
}

// ask asks for a change the way privd does.
func (f *fake) ask(pin string) (approved, cancelled *int) {
	approved, cancelled = new(int), new(int)
	c := Change{Title: "Lock", Waiting: func() bool { return *approved+*cancelled == 0 }}
	if pin != "" {
		c.NewHash = "#" + pin
	}
	c.Approve = func() {
		*approved++
		if err := f.l.SetHash(c.NewHash); err != nil {
			f.t.Error(err)
		}
	}
	c.Cancel = func() { *cancelled++ }
	f.l.Ask(c)
	return approved, cancelled
}

func TestTurnOn(t *testing.T) {
	f := newTest(t, "", 5, 0)
	ok, _ := f.ask("2580")
	f.shows("asked", "type the new PIN")
	f.pin("2581")
	f.shows("a slip", "isn't the new PIN")
	if *ok != 0 || f.fails != 0 {
		t.Error("a slip approved it or counts as a wrong try")
	}
	f.pin("2580")
	if *ok != 1 || f.saved.Hash != "#2580" {
		t.Fatalf("approved %d, saved %+v", *ok, f.saved)
	}
	f.want("on", false, true, true)
	f.after(5 * time.Minute)
	f.want("on and idle", true, false, false)
}

func TestChangeNeedsBothPINs(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	f.touch()
	f.pin("2580")
	ok, _ := f.ask("9035")
	f.shows("asked", "type the current PIN")
	f.pin("9035")
	f.shows("the new one first", "Wrong PIN")
	f.pin("2580")
	f.shows("then", "type the new PIN")
	if *ok != 0 {
		t.Fatal("approved with the old PIN only")
	}
	f.pin("9035")
	if *ok != 1 || f.saved.Hash != "#9035" {
		t.Fatalf("approved %d, saved %+v", *ok, f.saved)
	}
}

func TestTurnOff(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	ok, _ := f.ask("")
	// A PIN typed to unlock approves nothing else.
	f.touch()
	f.shows("locked", "Locked. Type the PIN")
	f.pin("2580")
	if *ok != 0 || !f.saved.On() {
		t.Fatal("unlocking turned the lock off")
	}
	f.shows("unlocked", "type the current PIN")
	f.pin("2580")
	if *ok != 1 || f.saved.On() {
		t.Fatalf("approved %d, saved %+v", *ok, f.saved)
	}
	f.want("off", false, true, true)
}

func TestChangeDropped(t *testing.T) {
	f := newTest(t, "", 0, 0)
	ok, cancelled := f.ask("2580")
	f.key(keyStop)
	if *cancelled != 1 || *ok != 0 {
		t.Error("not cancelled")
	}
	f.shows("cancelled", "")
	_, cancelled = f.ask("2580")
	f.shows("asked again", "type the new PIN")
	*cancelled = 1 // on the web page, or its time is up
	f.after(time.Second)
	f.shows("cancelled elsewhere", "")
}

func TestReplacedDuringACheck(t *testing.T) {
	f := newTest(t, "", 0, 0)
	first, _ := f.ask("2580")
	var second *int
	f.during = func() { f.during = nil; second, _ = f.ask("9035") }
	f.pin("2580")
	if *first != 0 || *second != 0 || f.saved.On() {
		t.Error("a replaced change went through")
	}
}

func TestTimeout(t *testing.T) {
	f := newTest(t, "2580", 0, 0)
	if f.l.SetTimeout(61) == nil || f.l.SetTimeout(-1) == nil || f.saved.Timeout != 0 {
		t.Error("bad idle time accepted")
	}
	if err := f.l.SetTimeout(10); err != nil || f.saved.Timeout != 10 || !f.saved.On() {
		t.Errorf("%v, saved %+v", err, f.saved)
	}
	if s := f.l.Status(); s != (Status{Present: true, On: true, Locked: true, Timeout: 10}) {
		t.Errorf("status %+v", s)
	}
}
