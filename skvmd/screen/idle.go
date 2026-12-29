// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"sync"
	"time"
)

// idle turns the touch screen off after a time without a touch.
type idle struct {
	mu   sync.Mutex
	last time.Time // of the last touch, or of something new to see
	off  bool
}

// active: there is something new to see.
func (i *idle) active(now time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.last = now
}

// touch reports whether the screen was off: that touch only turns it on.
func (i *idle) touch(now time.Time) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	was := i.off
	i.last, i.off = now, false
	return was
}

// update decides whether the screen is off now; left is the time until it
// may turn off (0 if it is off or stays on). after 0 is never; keep holds it
// on, and the time counts from when that ends.
func (i *idle) update(now time.Time, after time.Duration, keep bool) (off bool, left time.Duration) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if keep {
		i.last = now
	}
	i.off = after > 0 && now.Sub(i.last) >= after
	if after > 0 && !i.off {
		left = after - now.Sub(i.last)
	}
	return i.off, left
}
