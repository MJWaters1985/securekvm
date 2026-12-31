// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"errors"
	"io"
	"log"
	"testing"
	"testing/synctest"
	"time"

	"skvmd/confirm"
	"skvmd/portbutton"
)

func TestHoldHint(t *testing.T) {
	const s = time.Second
	for _, c := range []struct {
		held           time.Duration
		summary, title string
		danger         bool
	}{
		{2 * s, "", "", false},
		{3 * s, "turn SSH on", "Let go to confirm", false},
		{3 * s, "", "Deletes all settings in 12 s", true},
		{8 * s, "turn SSH on", "Deletes all settings in 7 s", true},
		{14*s + 900*time.Millisecond, "", "Deletes all settings in 1 s", true},
		{15 * s, "", "Deleting all settings", true},
	} {
		if title, _, danger := holdHint(withSwitch, c.held, c.summary); title != c.title || danger != c.danger {
			t.Errorf("%v, %q: %q, %v", c.held, c.summary, title, danger)
		}
	}
}

// The settings go only after the whole time, without letting go in between.
func TestResetHold(t *testing.T) {
	for _, c := range []struct {
		name  string
		ports *portbutton.Switcher
		held  time.Duration
		reset bool
	}{
		{"RM4PE, 10 s", portbutton.New(), 10 * time.Second, false},
		{"RM4PE, let go just before", portbutton.New(), 14900 * time.Millisecond, false},
		{"RM4PE", portbutton.New(), 15200 * time.Millisecond, true},
		{"RM1PE, let go just before", nil, 9900 * time.Millisecond, false},
		{"RM1PE", nil, 10200 * time.Millisecond, true},
	} {
		synctest.Test(t, func(t *testing.T) {
			start, resets := time.Now(), 0
			w := &buttonWatch{
				read: func() (bool, error) {
					d := time.Since(start) - time.Second
					if d > 30*time.Second {
						return false, errors.New("end of the test")
					}
					return d >= 0 && d < c.held, nil
				},
				pending: confirm.New(func(string) {}, func(string, string) {}),
				ports:   c.ports,
				reset:   func(time.Duration) { resets++ },
				log:     log.New(io.Discard, "", 0),
			}
			w.run()
			if (resets == 1) != c.reset || resets > 1 {
				t.Errorf("%s: %d resets", c.name, resets)
			}
		})
	}
}
