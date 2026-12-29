// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"testing"
	"time"

	"skvmd/pinlock"
)

func TestViewers(t *testing.T) {
	var v viewers
	t0 := time.Unix(1000, 0)
	if v.now(t0) != 0 {
		t.Error("someone watches at the start")
	}
	for _, c := range []struct {
		at             time.Duration
		n              int
		changed, began bool
	}{
		{0, 0, false, false},
		{time.Second, 1, true, true},
		{2 * time.Second, 1, false, false},
		{3 * time.Second, 2, true, false},
		{4 * time.Second, 0, true, false},
		{5 * time.Second, 1, true, true},
		{5*time.Second + pinlock.Lease, 1, true, true}, // the report came too late
	} {
		if ch, b := v.set(c.n, t0.Add(c.at)); ch != c.changed || b != c.began {
			t.Errorf("%d at %v: changed %v, began %v", c.n, c.at, ch, b)
		}
	}
	end := t0.Add(5*time.Second + 2*pinlock.Lease)
	if v.now(end.Add(-time.Millisecond)) != 1 || v.now(end) != 0 {
		t.Error("doesn't end with the service's reports")
	}
}
