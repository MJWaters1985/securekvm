// SPDX-License-Identifier: GPL-2.0-only

package button

import "time"

// Timing tells the gestures of one button apart.
type Timing struct {
	Tap time.Duration // released before this: Tap
	// Held at least HoldMin and released before HoldMax: Hold. Zero for a
	// button without that gesture.
	HoldMin, HoldMax time.Duration
	Reset            time.Duration // held this long: Reset, without a release
}

// Event is what a sample of the button completed.
type Event int

const (
	None Event = iota
	Down       // the press began
	Tap
	Hold
	Up    // released, and it was none of the gestures
	Reset // still down; nothing more comes until it is released
)

// Gestures turns samples of a button into events. A change counts once two
// samples in a row agree, so contact bounce is not a second press.
type Gestures struct {
	T Timing

	raw, down, spent bool
	since            time.Time
}

// Step takes one sample. held is how long the button has been down, 0 when
// it is up.
func (g *Gestures) Step(pressed bool, now time.Time) (ev Event, held time.Duration) {
	settled := pressed == g.raw
	g.raw = pressed
	switch {
	case settled && pressed && !g.down:
		g.down, g.spent, g.since = true, false, now
		return Down, 0
	case !g.down:
		return None, 0
	}
	held = now.Sub(g.since)
	if settled && !pressed {
		g.down = false
		switch {
		case g.spent:
			return Up, 0
		case held < g.T.Tap:
			return Tap, 0
		case held >= g.T.HoldMin && held < g.T.HoldMax:
			return Hold, 0
		}
		return Up, 0
	}
	if pressed && !g.spent && held >= g.T.Reset {
		g.spent = true
		return Reset, held
	}
	return None, held
}
