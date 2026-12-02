// SPDX-License-Identifier: GPL-2.0-only

package button

import (
	"context"
	"testing"
	"time"
)

// fakeClock advances by step on every now() call.
type fakeClock struct {
	t    time.Time
	step time.Duration
}

func (c *fakeClock) now() time.Time { c.t = c.t.Add(c.step); return c.t }

func TestWaitHeldNeedsAnUnbrokenHold(t *testing.T) {
	// Pressed for 6 polls, released once, then pressed for good.
	seq := []bool{true, true, true, true, true, true, false}
	i := 0
	pressed := func() (bool, error) {
		defer func() { i++ }()
		if i < len(seq) {
			return seq[i], nil
		}
		return true, nil
	}
	clk := &fakeClock{t: time.Unix(0, 0), step: time.Second}
	var maxBeforeRelease time.Duration
	err := WaitHeld(context.Background(), pressed, 10*time.Second, time.Millisecond, clk.now, func(h time.Duration) {
		if i < len(seq) && h > maxBeforeRelease {
			maxBeforeRelease = h
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if maxBeforeRelease >= 10*time.Second {
		t.Fatalf("held %v before the release", maxBeforeRelease)
	}
	if i < len(seq)+5 {
		t.Fatalf("returned after %d polls; the release should have restarted the count", i)
	}
}

func TestWaitHeldStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := WaitHeld(ctx, func() (bool, error) { return false, nil }, time.Second, time.Millisecond, time.Now, nil)
	if err != context.Canceled {
		t.Fatalf("got %v", err)
	}
}

func TestParseSpec(t *testing.T) {
	if s, err := ParseSpec("gpio5:28"); err != nil || s.Chip != "gpio5" || s.Line != 28 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"", "gpio5", ":28", "gpio5:x"} {
		if _, err := ParseSpec(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
