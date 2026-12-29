// SPDX-License-Identifier: GPL-2.0-only

package roundui

import (
	"context"
	"errors"
	"image"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"skvmd/screen"
	"skvmd/touch"
	"skvmd/wifi"
)

type rig struct {
	*UI
	page           string // "" for the clock
	scans, joins   int
	id             string
	pressed, gone  []string
	joinTakes      time.Duration
	joinedSecurity wifi.Security
	deg            int
	off            int
	stuck          bool // rotations can't be saved
}

func start(ctx context.Context) *rig {
	r := &rig{UI: New()}
	r.Page = func(id string, img *image.RGBA) { r.page = id }
	r.Scan = func(context.Context) ([]wifi.Network, error) {
		r.scans++
		return []wifi.Network{{SSID: []byte("Cafe"), Security: wifi.OWE, Signal: -50}}, nil
	}
	r.Join = func(_ context.Context, c wifi.Config) (string, error) {
		time.Sleep(r.joinTakes)
		r.joins++
		r.joinedSecurity = c.Security
		return "192.0.2.7", nil
	}
	r.Rotation = func() int { return r.deg }
	r.Rotate = func(deg int) error {
		if r.stuck {
			return errors.New("read-only")
		}
		r.deg = deg
		return nil
	}
	r.Timeout = func() int { return r.off }
	r.SetTimeout = func(sec int) error {
		if r.stuck {
			return errors.New("read-only")
		}
		r.off = sec
		return nil
	}
	r.Pending = func() (string, string) { return r.id, "add an SSH key" }
	r.Press = func(id string) { r.pressed = append(r.pressed, id); r.id = ""; r.Changed() }
	r.Cancel = func(id string) { r.gone = append(r.gone, id); r.id = ""; r.Changed() }
	go r.Run(ctx)
	return r
}

var (
	first   = image.Pt(180, 100) // the list's first row
	confirm = image.Pt(240, 276)
	cancel  = image.Pt(120, 276)
)

func run(t *testing.T, f func(t *testing.T, r *rig)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		r := start(ctx)
		f(t, r)
		stop()
		synctest.Wait()
	})
}

func (r *rig) touch(p image.Point) {
	r.Touch(touch.Event{Kind: touch.Down, At: p})
	synctest.Wait()
	r.Touch(touch.Event{Kind: touch.Up, At: p})
	synctest.Wait()
}

// openWifi opens the Wi-Fi setup from the clock.
func (r *rig) openWifi() {
	r.touch(first) // anywhere
	r.key(screen.RoundMenuKeys(), screen.MenuWifi)
}

func (r *rig) key(keys []screen.Key, label string) {
	for _, k := range keys {
		if k.Label == label {
			r.touch(k.Rect.Min.Add(k.Rect.Size().Div(2)))
			return
		}
	}
	panic("no key " + label)
}

func TestMenu(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		menu, turn := screen.RoundMenuKeys(), screen.RoundRotationKeys()
		r.touch(first)
		if r.page == "" || r.scans != 0 {
			t.Fatal("a touch on the clock opens the menu")
		}
		r.key(menu, screen.MenuClose)
		if r.page != "" {
			t.Fatal("not closed")
		}
		r.touch(first)
		r.key(menu, screen.MenuRotation)
		for _, want := range []int{270, 180} {
			if r.key(turn, screen.TurnLeft); r.deg != want {
				t.Fatalf("left: %d, want %d", r.deg, want)
			}
		}
		for _, want := range []int{270, 0, 90} {
			if r.key(turn, screen.TurnRight); r.deg != want {
				t.Fatalf("right: %d, want %d", r.deg, want)
			}
		}
		r.stuck = true
		page := r.page
		if r.key(turn, screen.TurnRight); r.deg != 90 || r.page == page {
			t.Error("a failure to save is not shown")
		}
		r.key(turn, screen.ValueDone)
		if r.page != "" {
			t.Error("not closed")
		}
		r.touch(first)
		r.key(menu, screen.MenuRotation)
		time.Sleep(idle + 2*time.Second)
		synctest.Wait()
		if r.page != "" {
			t.Error("left open")
		}
		// A change to confirm replaces the page; its touches turn nothing.
		r.touch(first)
		r.key(menu, screen.MenuRotation)
		r.id = "a"
		r.Changed()
		synctest.Wait()
		if r.key(turn, screen.TurnLeft); r.deg != 90 || r.scans != 0 {
			t.Error("turned while a change waited")
		}
	})
}

func TestAbout(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.touch(first)
		menu := r.page
		if r.key(screen.RoundMenuKeys(), screen.MenuAbout); r.page == menu {
			t.Error("not shown")
		}
		if r.key(screen.RoundAboutKeys(), screen.ValueDone); r.page != "" {
			t.Error("not closed")
		}
	})
}

func TestTimeout(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		keys := screen.RoundTimeoutKeys()
		r.touch(first)
		r.key(screen.RoundMenuKeys(), screen.MenuTimeout)
		if r.key(keys, screen.Longer); r.off != 0 {
			t.Fatal("longer than never:", r.off)
		}
		for _, want := range []int{1800, 600, 300, 120, 60, 30, 30} {
			if r.key(keys, screen.Shorter); r.off != want {
				t.Fatalf("shorter: %d, want %d", r.off, want)
			}
		}
		r.stuck = true
		page := r.page
		if r.key(keys, screen.Longer); r.off != 30 || r.page == page {
			t.Error("a failure to save is not shown")
		}
		r.stuck = false
		if r.key(keys, screen.Longer); r.off != 60 {
			t.Error("longer:", r.off)
		}
		if r.key(keys, screen.ValueDone); r.page != "" {
			t.Error("not closed")
		}
	})
}

func TestSetup(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.openWifi()
		if r.scans != 1 || r.page == "" {
			t.Fatal("the menu opens the setup", r.scans, r.page)
		}
		r.touch(first) // the network
		if r.joins != 1 || r.joinedSecurity != wifi.OWE {
			t.Fatal("not joined")
		}
		time.Sleep(idle + 2*time.Second)
		synctest.Wait()
		if r.page != "" {
			t.Error("left open")
		}
	})
}

// Dragging the list chooses nothing, the touch that chose a network neither
// types nor drags afterwards, a drag redraws the page, and a change that comes
// in between ends it.
func TestDrag(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.Scan = func(context.Context) ([]wifi.Network, error) {
			return []wifi.Network{{SSID: []byte("Home"), Security: wifi.WPA2, Signal: -50}}, nil
		}
		send := func(k touch.Kind, x, y int) string {
			r.Touch(touch.Event{Kind: k, At: image.Pt(x, y)})
			synctest.Wait()
			return r.page
		}
		r.openWifi()
		list := r.setup.Draw()
		send(touch.Down, first.X, first.Y)
		if slices.Equal(r.setup.Draw().Pix, list.Pix) {
			t.Error("the network under the finger is not shown")
		}
		send(touch.Move, first.X, first.Y-40)
		send(touch.Up, first.X, first.Y-40)
		if !slices.Equal(r.setup.Draw().Pix, list.Pix) {
			t.Error("dragging the list chose a network")
		}
		r.touch(first)
		keys := r.page
		if slices.Equal(r.setup.Draw().Pix, list.Pix) {
			t.Error("a touch did not choose the network")
		}
		if send(touch.Move, 100, 150) != keys || send(touch.Up, 100, 150) != keys {
			t.Error("the touch that opened the keyboard went on in it")
		}
		pressed := send(touch.Down, 180, 180)
		if pressed == keys || send(touch.Move, 182, 180) != pressed {
			t.Error("the letter under the finger is not shown")
		}
		if send(touch.Move, 100, 180) == pressed {
			t.Error("not dragged")
		}
		r.id = "a"
		r.Changed()
		synctest.Wait()
		confirm := r.page
		if send(touch.Move, 50, 180) != confirm || send(touch.Up, 50, 180) != confirm {
			t.Error("a drag went on over a change to confirm")
		}
	})
}

func TestConfirm(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.openWifi() // the setup is open when the change comes
		r.id = "a"
		r.Changed()
		synctest.Wait()
		r.touch(confirm)
		if len(r.pressed) != 0 {
			t.Fatal("a touch meant for the old page confirmed the change")
		}
		time.Sleep(settle)
		r.touch(image.Pt(180, 150)) // beside the keys
		if len(r.pressed) != 0 {
			t.Fatal("confirmed without its key")
		}
		r.touch(confirm)
		if len(r.pressed) != 1 || r.pressed[0] != "a" {
			t.Fatal(r.pressed)
		}
		synctest.Wait()
		if r.page != "" {
			t.Error("page left open")
		}
		r.id = "b"
		r.Changed()
		time.Sleep(settle)
		synctest.Wait()
		r.touch(cancel)
		if len(r.gone) != 1 || r.gone[0] != "b" || len(r.pressed) != 1 {
			t.Error(r.gone, r.pressed)
		}
	})
}

// A change replaced by another, without the screen hearing of it yet: the
// touch must not confirm the new one.
func TestReplaced(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.id = "a"
		r.Changed()
		synctest.Wait()
		time.Sleep(settle)
		synctest.Wait()
		r.id = "b"
		r.touch(confirm)
		if len(r.pressed) != 0 {
			t.Error("confirmed", r.pressed)
		}
	})
}

func TestConfirmWhileJoining(t *testing.T) {
	run(t, func(t *testing.T, r *rig) {
		r.joinTakes = 10 * time.Second
		r.openWifi()
		r.touch(first)
		r.id = "a"
		r.Changed()
		synctest.Wait()
		page := r.page
		time.Sleep(11 * time.Second)
		synctest.Wait()
		if r.joins != 1 || r.page != page {
			t.Error("the result covered the change waiting for confirmation")
		}
		r.touch(cancel)
		r.openWifi()
		if r.scans != 2 {
			t.Error("the setup doesn't open again")
		}
	})
}

func TestKeys(t *testing.T) {
	keys := screen.RoundConfirmKeys()
	if screen.RoundHit(keys, confirm) != screen.RoundYes || screen.RoundHit(keys, cancel) != screen.RoundNo {
		t.Error("the test's points are not on the keys")
	}
}
