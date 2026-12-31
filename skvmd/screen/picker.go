// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"time"
)

// Choosing a computer on the front display. The first touch only opens the
// picker, a page with a box for each port; a second, separate tap on a box
// chooses it. A brush against the screen, a finger that stays on it, a
// slide or a report the controller made up doesn't switch anything.
const (
	pickerGap   = 400 * time.Millisecond // finger off the screen before a tap counts
	pickerPress = 2 * time.Second        // a longer press is not a tap
	pickDone    = 2 * time.Second        // stays to show the new choice
)

// panelTouch is a report from the panel, in page pixels. lost: reports are
// missing, so whatever was going on doesn't count.
type panelTouch struct {
	down, lost bool
	x, y       int
	at         time.Time
	locks      bool // it was for the PIN lock, not for the picker
	covered    bool // a message covered the page
}

type picker struct {
	open  bool
	until time.Time
	lock  bool // there is a box to lock the device

	down  bool // a finger is on the screen
	armed bool // and lifting it chooses box
	box   int
	since time.Time
	last  time.Time // last report
}

// touch handles a report and returns the chosen box, 0 for none. The picker
// closes when nobody touches it for keep.
func (p *picker) touch(t panelTouch, keep time.Duration) int {
	quiet := t.at.Sub(p.last) >= pickerGap
	p.last = t.at
	switch {
	case t.lost || t.locks:
		p.down, p.armed = false, false
	case t.down && p.down: // still on the screen, perhaps moved
		if boxAt(t.x, t.y, p.lock) != p.box {
			p.armed = false
		}
	case t.down:
		p.down, p.since, p.box = true, t.at, boxAt(t.x, t.y, p.lock)
		p.armed = p.open && quiet && p.box != 0 && !t.covered
		p.open, p.until = true, t.at.Add(keep)
	default:
		chosen := p.down && p.armed && t.at.Sub(p.since) <= pickerPress
		p.down, p.armed = false, false
		if chosen {
			return p.box
		}
	}
	return 0
}

// expire closes the picker when its time is up.
func (p *picker) expire(now time.Time) {
	if p.open && !now.Before(p.until) {
		p.close()
	}
}

// close also makes a finger that is on the screen now count for nothing.
func (p *picker) close() { p.open, p.armed = false, false }

// show opens the picker for keep, or shows a choice for a moment.
func (p *picker) show(now time.Time, keep time.Duration) { p.open, p.until = true, now.Add(keep) }

// Boxes on the page: one per port, and a narrow one that locks the device
// if there is a PIN lock (boxLock).
const (
	boxes   = 4
	boxLock = boxes + 1
	boxGap  = 8
	boxTop  = 6
	lockW   = 76
)

// boxRect is where a box is.
func boxRect(box int, lock bool) image.Rectangle {
	all := Width - boxGap
	if lock {
		all -= lockW + boxGap
	}
	if box == boxLock {
		return image.Rect(all+boxGap, boxTop, all+boxGap+lockW, Height-boxTop)
	}
	step := all / boxes
	x := boxGap + (box-1)*step
	return image.Rect(x, boxTop, x+step-boxGap, Height-boxTop)
}

// boxAt is the box at a page position, 0 for none. A finger just above or
// below a box means that box.
func boxAt(x, y int, lock bool) int {
	n := boxes
	if lock {
		n = boxLock
	}
	for b := 1; b <= n; b++ {
		if r := boxRect(b, lock); x >= r.Min.X && x < r.Max.X && y >= 0 && y < Height {
			return b
		}
	}
	return 0
}
