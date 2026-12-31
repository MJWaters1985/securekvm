// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

const keep = 8 * time.Second

// step is a report ms after the start; x < 0: the finger is up.
type step struct{ ms, x int }

func play(p *picker, steps ...step) (port, at int) {
	for i, s := range steps {
		t := panelTouch{down: s.x >= 0, x: s.x, y: 80, at: t0.Add(time.Duration(s.ms) * time.Millisecond)}
		if got := p.touch(t, keep); got != 0 {
			return got, i
		}
	}
	return 0, -1
}

func TestPicker(t *testing.T) {
	const b1, b2, b4 = 80, 240, 560 // inside boxes 1, 2 and 4
	for name, c := range map[string]struct {
		steps []step
		port  int
	}{
		"touch, then a tap":              {[]step{{0, b1}, {80, -1}, {1000, b2}, {1090, -1}}, 2},
		"the last box":                   {[]step{{0, b1}, {80, -1}, {1000, b4}, {1090, -1}}, 4},
		"one touch only opens":           {[]step{{0, b2}, {80, -1}}, 0},
		"a long first touch":             {[]step{{0, b2}, {500, b2}, {3000, -1}}, 0},
		"second tap too soon":            {[]step{{0, b2}, {80, -1}, {300, b2}, {360, -1}}, 0},
		"a held finger that flickers":    {[]step{{0, b2}, {900, b2}, {905, -1}, {915, b2}, {1800, b2}, {1805, -1}, {1815, b2}}, 0},
		"a slide to another box":         {[]step{{0, b1}, {80, -1}, {1000, b1}, {1050, b2}, {1100, -1}}, 0},
		"a slide there and back":         {[]step{{0, b1}, {80, -1}, {1000, b1}, {1050, b2}, {1080, b1}, {1100, -1}}, 0},
		"between the boxes":              {[]step{{0, b1}, {80, -1}, {1000, 163}, {1090, -1}}, 0},
		"the second touch rests on it":   {[]step{{0, b1}, {80, -1}, {1000, b2}, {3500, -1}}, 0},
		"up without down":                {[]step{{0, -1}, {1000, -1}}, 0},
		"a third touch after a slow one": {[]step{{0, b1}, {80, -1}, {1000, b2}, {3500, -1}, {4000, b2}, {4100, -1}}, 2},
	} {
		if port, _ := play(&picker{}, c.steps...); port != c.port {
			t.Errorf("%s: port %d, want %d", name, port, c.port)
		}
	}

	// After the time is up, the next touch opens it again and no more.
	var p picker
	play(&p, step{0, b1}, step{80, -1})
	if p.expire(t0.Add(keep - time.Millisecond)); !p.open {
		t.Error("closed too soon")
	}
	if p.expire(t0.Add(keep)); p.open {
		t.Error("still open")
	}
	if port, _ := play(&p, step{9000, b2}, step{9080, -1}); port != 0 || !p.open {
		t.Errorf("reopening chose %d, open %v", port, p.open)
	}
	// Closed while a finger is on a box: lifting it chooses nothing.
	play(&p, step{10000, b2})
	p.close()
	if port, _ := play(&p, step{10080, -1}); port != 0 {
		t.Errorf("chose %d on a closed picker", port)
	}
	// Reports were lost while a finger was on a box.
	p = picker{}
	play(&p, step{0, b1}, step{80, -1}, step{1000, b2})
	p.touch(panelTouch{lost: true, at: t0.Add(1010 * time.Millisecond)}, keep)
	if port, _ := play(&p, step{1080, -1}); port != 0 {
		t.Errorf("chose %d after losing reports", port)
	}
}

func TestBoxAt(t *testing.T) {
	for _, lock := range []bool{false, true} {
		seen := map[int]int{}
		for x := -5; x < Width+5; x++ {
			seen[boxAt(x, 80, lock)]++
		}
		n := boxes
		if lock {
			n = boxLock
		}
		page := image.Rect(boxGap, 0, Width-boxGap+1, Height)
		for b := 1; b <= n; b++ {
			r := boxRect(b, lock)
			if seen[b] != r.Dx() || r.Dx() < 70 || !r.In(page) {
				t.Errorf("lock %v: box %d at %v takes %d", lock, b, r, seen[b])
			}
			if b > 1 && r.Min.X-boxRect(b-1, lock).Max.X < boxGap {
				t.Errorf("lock %v: box %d is too close to the one before", lock, b)
			}
		}
		if boxAt(80, -1, lock) != 0 || boxAt(80, Height, lock) != 0 {
			t.Error("a box outside the page")
		}
		if !lock && seen[boxLock] != 0 {
			t.Error("a box to lock without a lock")
		}
	}
}

func event(typ, code uint16, val int32) []byte {
	b := make([]byte, eventSize)
	binary.NativeEndian.PutUint16(b[timeSize:], typ)
	binary.NativeEndian.PutUint16(b[timeSize+2:], code)
	binary.NativeEndian.PutUint32(b[timeSize+4:], uint32(val))
	return b
}

func TestReadTouches(t *testing.T) {
	syn := event(evSyn, synReport, 0)
	r, w := io.Pipe()
	go func() {
		for _, group := range [][][]byte{
			{syn}, // nothing on the screen
			{event(evAbs, absX, 91), event(evAbs, absY, 500), event(evKey, btnTouch, 1), syn},
			{event(evAbs, absY, 510), syn},
			{event(evKey, btnTouch, 0), syn},
			{event(evAbs, absX, 1), event(evKey, btnTouch, 1), syn, event(evSyn, synDropped, 0), syn},
			{event(evKey, btnTouch, 0), syn},
		} {
			w.Write(bytes.Join(group, nil))
		}
		w.Write([]byte{1, 2, 3})
	}()
	var got []panelTouch
	err := readTouches(r, func() time.Time { return t0 }, func(t panelTouch) { got = append(got, t) })
	want := []panelTouch{{down: true, x: 500, y: 80, at: t0}, {down: true, x: 510, y: 80, at: t0}, {x: 510, y: 80, at: t0},
		{down: true, x: 510, y: 170, at: t0}, {lost: true, x: 510, y: 170, at: t0}}
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != len(want) {
		t.Fatalf("%v, %+v", err, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("report %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWaitPick(t *testing.T) {
	s := &Screen{picks: make(chan pick, 1)}
	s.choose(2, time.Now())
	s.choose(3, time.Now())
	if p := s.WaitPick(time.Second); p != 3 {
		t.Errorf("got %d, want the last choice", p)
	}
	s.choose(2, time.Now().Add(-pickValid))
	if p := s.WaitPick(20 * time.Millisecond); p != 0 {
		t.Errorf("an old choice counted: %d", p)
	}
	first := make(chan int)
	go func() { first <- s.WaitPick(10 * time.Second) }()
	for {
		s.mu.Lock()
		w := s.waiting
		s.mu.Unlock()
		if w != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second := make(chan int)
	go func() { second <- s.WaitPick(10 * time.Second) }()
	if p := <-first; p != 0 {
		t.Errorf("the older call got %d", p)
	}
	s.choose(4, time.Now())
	if p := <-second; p != 4 {
		t.Errorf("the newer call got %d", p)
	}
}

// guard is a PIN lock that takes the touches while it is locked.
type guard struct {
	locked bool
	taps   []image.Point
	lifts  int
}

func (g *guard) Tap(p image.Point) bool { g.taps = append(g.taps, p); return g.locked }
func (g *guard) Lift()                  { g.lifts++ }
func (g *guard) On() bool               { return true }
func (g *guard) LockNow(string) error   { g.locked = true; return nil }

// Whoever gets a finger when it comes down gets it until it is up.
func TestRoute(t *testing.T) {
	g := &guard{locked: true}
	s := &Screen{guard: g, poke: make(chan struct{}, 1)}
	var o owner
	send := func(ms int, down bool) panelTouch {
		return s.route(&o, panelTouch{down: down, x: 50, y: 60, at: t0.Add(time.Duration(ms) * time.Millisecond)})
	}
	if !send(0, true).locks {
		t.Fatal("a touch got past the lock")
	}
	g.locked = false // that was the last key of the right PIN
	if !send(20, true).locks || !send(100, false).locks {
		t.Error("the finger on the keypad went on to the picker")
	}
	if !send(110, true).locks || !send(300, false).locks || len(g.taps) != 1 {
		t.Errorf("a flicker counts as another touch: %v", g.taps)
	}
	if send(1000, true).locks || len(g.taps) != 2 || g.taps[1] != image.Pt(50, 60) {
		t.Errorf("a new touch: %v", g.taps)
	}
	g.locked = true
	if send(1050, false).locks || g.lifts != 2 {
		t.Error("the end of a touch changed hands")
	}

	// A message covers the page: what is behind it can't be meant.
	s.Message("Computer 2", "", time.Hour)
	g.locked = false
	if !send(2000, true).covered || s.msg.Load() != nil {
		t.Error("the message is still there")
	}
	p := picker{open: true, until: t0.Add(time.Hour)}
	box := boxRect(2, false).Min.X + 20
	p.touch(panelTouch{down: true, covered: true, x: box, y: 80, at: t0.Add(3 * time.Second)}, keep)
	if got := p.touch(panelTouch{x: box, y: 80, at: t0.Add(3100 * time.Millisecond)}, keep); got != 0 {
		t.Errorf("chose %d behind a message", got)
	}
}
