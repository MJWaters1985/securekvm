// SPDX-License-Identifier: GPL-2.0-only

// Package roundui runs the GL-RMQ1's touch screen: a settings menu
// with the Wi-Fi setup, the picture's rotation, the screen's timeout and what
// this firmware is, and confirming a change that the web page asked for. The clock and messages are
// the screen package's own.
package roundui

import (
	"context"
	"image"
	"slices"
	"strconv"
	"sync"
	"time"

	"skvmd/about"
	"skvmd/screen"
	"skvmd/settings"
	"skvmd/touch"
	"skvmd/wifi"
)

const (
	// idle: the setup closes by itself, so that a half-typed password does
	// not stay on the screen.
	idle = 2 * time.Minute
	// settle: touches right after a confirmation page appears were meant
	// for what was there before.
	settle = time.Second
)

// UI is the touch screen's behaviour. All fields must be set before Run.
type UI struct {
	Scan func(context.Context) ([]wifi.Network, error)
	// Join connects to the network and saves it; address is the device's.
	Join func(context.Context, wifi.Config) (address string, err error)
	// Rotation is the picture's, in degrees clockwise; Rotate changes and
	// saves it.
	Rotation func() int
	Rotate   func(deg int) error
	// Timeout is how many seconds without a touch turn the screen off, one of
	// settings.ScreenTimeouts; SetTimeout changes and saves it.
	Timeout    func() int
	SetTimeout func(seconds int) error
	// Version is the firmware's.
	Version string
	// Page shows a picture over the clock; nil takes it away.
	Page func(id string, img *image.RGBA)
	// Pending is the change waiting to be confirmed, id "" for none.
	Pending func() (id, summary string)
	Press   func(id string)
	Cancel  func(id string)

	mu      sync.Mutex
	touches []touch.Event // not handled yet
	touched chan struct{}
	changed chan struct{}
	results chan func()

	view  view
	setup *screen.WifiSetup // in viewWifi
	last  time.Time         // of the last touch in the setup
	busy  bool              // joining
	asked string            // the change on the screen
	since time.Time
	page  int
	now   func() time.Time
}

type view int

const (
	viewHome view = iota
	viewMenu
	viewRotation
	viewTimeout
	viewAbout
	viewWifi
)

// New returns a UI; the caller sets its functions and starts Run.
func New() *UI {
	return &UI{touched: make(chan struct{}, 1), changed: make(chan struct{}, 1),
		results: make(chan func(), 4), now: time.Now}
}

// Touch passes on what a finger did, in the page's coordinates. It doesn't
// wait: of movements only the latest counts, and what comes much faster than
// the screen follows is dropped.
func (u *UI) Touch(e touch.Event) {
	u.mu.Lock()
	if n := len(u.touches); n > 0 && e.Kind == touch.Move && u.touches[n-1].Kind == touch.Move {
		u.touches[n-1] = e
	} else if n < 16 {
		u.touches = append(u.touches, e)
	}
	u.mu.Unlock()
	select {
	case u.touched <- struct{}{}:
	default:
	}
}

func (u *UI) next() (e touch.Event, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.touches) == 0 {
		return e, false
	}
	e = u.touches[0]
	u.touches = u.touches[1:]
	return e, true
}

// Changed says that Pending may have changed. It never blocks and may be
// called with locks held.
func (u *UI) Changed() {
	select {
	case u.changed <- struct{}{}:
	default:
	}
}

// Run handles the screen until ctx ends.
func (u *UI) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.touched:
			for e, ok := u.next(); ok; e, ok = u.next() {
				u.checkPending() // before the touch: it must not hit an old page
				u.touch(ctx, e)
			}
		case <-u.changed:
			u.checkPending()
		case f := <-u.results:
			f()
		case <-t.C:
			u.checkPending()
			if u.view != viewHome && !(u.view == viewWifi && u.busy) && u.now().Sub(u.last) >= idle {
				u.close()
			}
		}
	}
}

func (u *UI) show(img *image.RGBA) {
	u.page++
	u.Page("round"+strconv.Itoa(u.page), img)
}

func (u *UI) close() {
	u.view, u.setup = viewHome, nil
	u.Page("", nil)
}

// checkPending puts a waiting change on the screen, in place of the setup.
func (u *UI) checkPending() {
	id, summary := u.Pending()
	if id == u.asked {
		return
	}
	u.asked, u.since = id, u.now()
	if id == "" {
		u.close()
		return
	}
	u.view, u.setup = viewHome, nil
	u.show(screen.RoundConfirm(summary))
}

// touch handles what a finger did. Keys act when it comes down, except the
// keyboard's letters, which can also be dragged.
func (u *UI) touch(ctx context.Context, e touch.Event) {
	typing := u.asked == "" && u.view == viewWifi
	switch e.Kind {
	case touch.Down:
		if typing && u.setup.Down(e.At, e.Again) {
			u.last = u.now()
			u.show(u.setup.Draw())
		} else if !e.Again {
			u.tap(ctx, e.At)
		}
	case touch.Move:
		if typing && u.setup.Move(e.At) {
			u.last = u.now()
			u.show(u.setup.Draw())
		}
	case touch.Up:
		if !typing {
			return
		}
		if a, held := u.setup.Up(); held {
			u.last = u.now()
			u.do(ctx, a)
		}
	}
}

func (u *UI) tap(ctx context.Context, p image.Point) {
	if u.asked != "" {
		if u.now().Sub(u.since) < settle {
			return
		}
		id := u.asked
		switch screen.RoundHit(screen.RoundConfirmKeys(), p) {
		case screen.RoundYes:
			go u.Press(id) // the change can take a moment
		case screen.RoundNo:
			go u.Cancel(id)
		}
		return
	}
	u.last = u.now()
	switch u.view {
	case viewHome:
		u.view = viewMenu
		u.show(screen.RoundMenu())
		return
	case viewMenu:
		switch screen.RoundHit(screen.RoundMenuKeys(), p) {
		case screen.MenuWifi:
			if u.busy {
				return // a network is still being joined
			}
			u.view, u.setup = viewWifi, screen.NewWifiSetup()
			u.show(u.setup.Draw())
			u.scan(ctx)
		case screen.MenuRotation:
			u.view = viewRotation
			u.show(screen.RoundRotation(u.Rotation(), ""))
		case screen.MenuTimeout:
			u.view = viewTimeout
			u.show(screen.RoundTimeout(settings.TimeoutText(u.Timeout()), ""))
		case screen.MenuAbout:
			u.view = viewAbout
			u.show(screen.RoundAbout(u.Version, about.Copyright, about.License+", no warranty"))
		case screen.MenuClose:
			u.close()
		}
		return
	case viewRotation:
		u.turn(screen.RoundHit(screen.RoundRotationKeys(), p))
		return
	case viewTimeout:
		u.timeout(screen.RoundHit(screen.RoundTimeoutKeys(), p))
		return
	case viewAbout:
		if screen.RoundHit(screen.RoundAboutKeys(), p) != "" {
			u.close()
		}
		return
	}
	u.do(ctx, u.setup.Tap(p))
}

// do does what the Wi-Fi setup asks for, and shows its page.
func (u *UI) do(ctx context.Context, a screen.WifiAction) {
	switch s := u.setup; a {
	case screen.WifiClose:
		u.close()
		return
	case screen.WifiScan:
		u.scan(ctx)
	case screen.WifiJoin:
		u.busy = true
		c := s.Config
		c.SSID = append([]byte(nil), c.SSID...)
		go func() {
			addr, err := u.Join(ctx, c)
			u.done(ctx, func() {
				u.busy, u.last = false, u.now()
				if u.setup == s {
					s.Joined(err, addr)
					u.show(s.Draw())
				}
			})
		}()
	}
	u.show(u.setup.Draw())
}

// turn handles a key of the rotation page. The page turns at once, and what
// is touched with it, so a wrong turn can always be undone.
func (u *UI) turn(key string) {
	deg := u.Rotation()
	switch key {
	case screen.TurnLeft:
		deg += 270
	case screen.TurnRight:
		deg += 90
	case screen.ValueDone:
		u.close()
		return
	default:
		return
	}
	note := failed(u.Rotate(deg % 360))
	u.show(screen.RoundRotation(u.Rotation(), note))
}

// timeout handles a key of the timeout page.
func (u *UI) timeout(key string) {
	l := settings.ScreenTimeouts
	i := max(0, slices.Index(l, u.Timeout()))
	switch key {
	case screen.Shorter:
		i = max(0, i-1)
	case screen.Longer:
		i = min(len(l)-1, i+1)
	case screen.ValueDone:
		u.close()
		return
	default:
		return
	}
	note := failed(u.SetTimeout(l[i]))
	u.show(screen.RoundTimeout(settings.TimeoutText(u.Timeout()), note))
}

// failed is what a page says when a setting could not be saved.
func failed(err error) string {
	if err == nil {
		return ""
	}
	return "The setting was not saved"
}

func (u *UI) scan(ctx context.Context) {
	s := u.setup
	go func() {
		l, err := u.Scan(ctx)
		u.done(ctx, func() {
			if u.setup == s {
				s.SetNetworks(l, err)
				u.show(s.Draw())
			}
		})
	}()
}

func (u *UI) done(ctx context.Context, f func()) {
	select {
	case u.results <- f:
	case <-ctx.Done():
	}
}
