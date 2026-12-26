// SPDX-License-Identifier: GPL-2.0-only

package button

import (
	"testing"
	"time"
)

var (
	oneGesture = Timing{Tap: 3 * time.Second, Reset: 10 * time.Second}
	front      = Timing{Tap: time.Second, HoldMin: 3 * time.Second, HoldMax: 8 * time.Second, Reset: 10 * time.Second}
)

// play samples a button every 20 ms. Each step is down or up for a time.
func play(tm Timing, steps ...time.Duration) (evs []Event) {
	g := Gestures{T: tm}
	now := time.Unix(1_800_000_000, 0)
	down := true
	for _, d := range append(steps, time.Second) {
		for end := now.Add(d); now.Before(end); now = now.Add(20 * time.Millisecond) {
			if ev, _ := g.Step(down, now); ev != None {
				evs = append(evs, ev)
			}
		}
		down = !down
	}
	return evs
}

func TestGestures(t *testing.T) {
	const ms, s = time.Millisecond, time.Second
	for name, tc := range map[string]struct {
		tm    Timing
		steps []time.Duration
		want  []Event
	}{
		"quick tap":        {front, []time.Duration{60 * ms}, []Event{Down, Tap}},
		"two taps":         {front, []time.Duration{100 * ms, 100 * ms, 100 * ms}, []Event{Down, Tap, Down, Tap}},
		"bounce":           {front, []time.Duration{100 * ms, 20 * ms, 100 * ms}, []Event{Down, Tap}},
		"a spike":          {front, []time.Duration{20 * ms}, nil},
		"between":          {front, []time.Duration{2 * s}, []Event{Down, Up}},
		"hold":             {front, []time.Duration{4 * s}, []Event{Down, Hold}},
		"too long to hold": {front, []time.Duration{9 * s}, []Event{Down, Up}},
		"reset":            {front, []time.Duration{15 * s}, []Event{Down, Reset, Up}},
		"RM1PE press":      {oneGesture, []time.Duration{2 * s}, []Event{Down, Tap}},
		"RM1PE long press": {oneGesture, []time.Duration{5 * s}, []Event{Down, Up}},
		"RM1PE reset":      {oneGesture, []time.Duration{11 * s}, []Event{Down, Reset, Up}},
	} {
		got := play(tc.tm, tc.steps...)
		same := len(got) == len(tc.want)
		for i := 0; same && i < len(got); i++ {
			same = got[i] == tc.want[i]
		}
		if !same {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// Letting go in the middle starts the count for a reset again.
func TestResetNeedsAnUnbrokenHold(t *testing.T) {
	const s = time.Second
	for _, ev := range play(front, 9*s, 100*time.Millisecond, 9*s) {
		if ev == Reset {
			t.Fatal("reset after two shorter holds")
		}
	}
}
