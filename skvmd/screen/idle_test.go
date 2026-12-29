// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"testing"
	"time"
)

func TestIdle(t *testing.T) {
	var i idle
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	const after = 30 * time.Second
	i.active(at(0))
	if off, left := i.update(at(10), after, false); off || left != 20*time.Second {
		t.Fatal(off, left)
	}
	if i.touch(at(10)) {
		t.Fatal("a touch on a lit screen must count")
	}
	if off, _ := i.update(at(39), after, false); off {
		t.Fatal("off too early")
	}
	if off, left := i.update(at(40), after, false); !off || left != 0 {
		t.Fatal("not off", left)
	}
	if !i.touch(at(50)) || i.touch(at(51)) {
		t.Fatal("only the first touch turns it on")
	}
	if off, _ := i.update(at(52), after, false); off {
		t.Fatal("off after a touch")
	}
	// Something waiting for the owner keeps it on; the time counts from then.
	if off, _ := i.update(at(500), after, true); off {
		t.Fatal("off with a change waiting")
	}
	if off, _ := i.update(at(529), after, false); off {
		t.Fatal("off too early after that")
	}
	if off, _ := i.update(at(530), after, false); !off {
		t.Fatal("not off after that")
	}
	i.active(at(540)) // a new page
	if off, _ := i.update(at(541), after, false); off {
		t.Fatal("something new was not shown")
	}
	if off, left := i.update(at(100000), 0, false); off || left != 0 {
		t.Fatal("0 is never")
	}
}
