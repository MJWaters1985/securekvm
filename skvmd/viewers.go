// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"sync"
	"time"

	"skvmd/pinlock"
)

// viewers is how many people watch remotely, as the web service reports. It
// repeats that well within pinlock.Lease; without that nobody watches (the
// service ended).
type viewers struct {
	mu    sync.Mutex
	n     int
	until time.Time
}

// set says whether the number changed, and whether it was none before.
func (v *viewers) set(n int, now time.Time) (changed, began bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	was := v.at(now)
	v.n, v.until = max(0, n), now.Add(pinlock.Lease)
	return v.n != was, was == 0 && v.n > 0
}

func (v *viewers) now(now time.Time) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.at(now)
}

func (v *viewers) at(now time.Time) int {
	if now.Before(v.until) {
		return v.n
	}
	return 0
}
