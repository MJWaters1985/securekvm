// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"fmt"
	"log"
	"time"

	"skvmd/button"
	"skvmd/confirm"
	"skvmd/led"
	"skvmd/pinlock"
	"skvmd/portbutton"
	"skvmd/screen"
	"skvmd/settings"
)

// Every board has one button. Held for long enough, it resets the settings.
//
// On the RM1PE and RMQ1 a press shorter than 3 seconds confirms a change waiting for
// it (skvmd/confirm). On the RM4PE a tap changes computers, so confirming
// there takes a hold of 3 to 8 seconds: a change that a taken-over web
// service asks for must not be confirmed by someone who only wanted the
// next computer. It also takes longer to reset the settings there, as that
// button is pressed more often. The RMQ1 is like the RM1PE; its screen has a
// Confirm key too. Both screens count down.

var (
	oneGesture = button.Timing{Tap: 3 * time.Second, Reset: 10 * time.Second}
	withSwitch = button.Timing{Tap: time.Second, HoldMin: 3 * time.Second, HoldMax: 8 * time.Second, Reset: 15 * time.Second}
)

// pickWait is how long switch.wait waits before it returns nothing.
const pickWait = 10 * time.Second

// portLabel is a computer in the audit log.
func portLabel(names []string, port int) string {
	if port >= 1 && port <= len(names) && names[port-1] != "" {
		return fmt.Sprintf("port %d (%s)", port, names[port-1])
	}
	return fmt.Sprintf("port %d", port)
}

func portByButton(names []string, port int) string {
	return portLabel(names, port) + ", with the button on the device"
}

// buttonWatch acts on the button. From two seconds in, the LED blinks blue
// and white so the owner knows it is counting, and letting go puts it back
// (ledBack); the RM4PE's front display says what letting go would do.
type buttonWatch struct {
	read    func() (bool, error)
	led     *led.LED
	ledBack func() error
	front   *screen.Screen
	pending *confirm.Confirmer
	ports   *portbutton.Switcher // nil without a port switch
	lock    *pinlock.Lock        // nil without a front screen to type a PIN on
	reset   func(held time.Duration)
	log     *log.Logger
}

// hintFrom is when the display starts to say what holding the button does.
const hintFrom = 3 * time.Second

// holdHint is what the front display says while the button is held: nothing
// at first, then what letting go confirms, then how long until all settings
// are deleted.
func holdHint(t button.Timing, held time.Duration, summary string) (title, sub string, danger bool) {
	switch {
	case held < hintFrom:
		return "", "", false
	case summary != "" && held < t.HoldMax:
		return "Let go to confirm", summary, false
	}
	left := int((t.Reset - held + time.Second - 1) / time.Second)
	if left < 1 {
		return "Deleting all settings", "The KVM restarts.", true
	}
	return fmt.Sprintf("Deletes all settings in %d s", left), "Let go of the button to cancel.", true
}

func (w *buttonWatch) run() {
	g := button.Gestures{T: oneGesture}
	if w.ports != nil {
		g.T = withSwitch
	}
	var id, summary string // the change that waited when the press began
	blinking, hint := false, ""
	for range time.Tick(20 * time.Millisecond) {
		pressed, err := w.read()
		if err != nil {
			w.log.Printf("reset button: %v", err)
			return
		}
		ev, held := g.Step(pressed, time.Now())
		// While the device is locked the button only resets the settings.
		locked := w.lock != nil && w.lock.Locked()
		if locked {
			id = ""
		}
		switch ev {
		case button.Down:
			if !locked {
				id, summary = w.pending.Current()
			}
			if w.lock != nil {
				w.lock.Activity()
			}
		case button.Tap:
			switch {
			case w.ports == nil:
				w.confirm(id)
			case locked:
				if !w.pending.Waiting() { // the display says so then
					w.front.Message("Locked", "Touch the screen to type the PIN.", 3*time.Second)
				}
			case id != "" || w.pending.Waiting():
				// The front display asks for a hold: neither confirm nor
				// change computers under it.
			case settings.ButtonSwitch():
				w.ports.Tap()
			}
		case button.Hold:
			w.confirm(id)
		case button.Reset:
			title, sub, _ := holdHint(g.T, held, "")
			w.front.Warn(title, sub, time.Minute)
			w.reset(g.T.Reset)
			return
		}
		if w.led != nil {
			switch {
			case held >= 2*time.Second:
				blinking = true
				c := led.Blue
				if (held/(250*time.Millisecond))%2 == 1 {
					c = led.White
				}
				_ = w.led.Set(c)
			case blinking:
				blinking = false
				_ = w.ledBack()
			}
		}
		if w.ports == nil && w.front == nil {
			continue
		}
		if id == "" {
			summary = ""
		}
		title, sub, danger := holdHint(g.T, held, summary)
		if title != hint {
			hint = title
			if danger {
				w.front.Warn(title, sub, g.T.Reset)
			} else {
				w.front.Message(title, sub, g.T.Reset)
			}
		}
	}
}

func (w *buttonWatch) confirm(id string) {
	go func() { // the change can take a moment
		if id != "" && w.pending.Press(id) {
			w.log.Print("reset button: confirmed the waiting change")
		}
	}()
}
