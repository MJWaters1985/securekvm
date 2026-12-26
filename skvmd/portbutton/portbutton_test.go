// SPDX-License-Identifier: GPL-2.0-only

package portbutton

import (
	"io"
	"log"
	"slices"
	"sync"
	"testing"
	"time"

	"skvmd/settings"
)

func state(port int, connected ...int) settings.SwitchState {
	st := settings.SwitchState{Present: true, Port: port}
	for p := 1; p <= settings.SwitchPorts; p++ {
		on := slices.Contains(connected, p)
		// Computer 2 has only USB (it is asleep), the others only video.
		st.Ports = append(st.Ports, settings.SwitchPort{Port: p, HDMI: on && p != 2, USB: on && p == 2})
	}
	return st
}

func TestNext(t *testing.T) {
	for _, tc := range []struct {
		st         settings.SwitchState
		from, want int
	}{
		{state(1, 1, 2, 3, 4), 1, 2},
		{state(1, 1, 2, 3, 4), 4, 1},
		{state(1, 1, 4), 1, 4},
		{state(1, 1, 4), 4, 1},
		{state(3, 1), 3, 1}, // the selected one is off
		{state(2, 2), 2, 2},
		{state(2), 2, 2},
		{settings.SwitchState{}, 1, 1},
	} {
		if got := Next(tc.st, tc.from); got != tc.want {
			t.Errorf("%+v after %d: %d, want %d", tc.st, tc.from, got, tc.want)
		}
	}
}

type fake struct {
	mu       sync.Mutex
	st       settings.SwitchState
	direct   []int // switches made without the web service
	fallback []int
	last     string
}

func (f *fake) set(port int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.Port = port
}

func newTest(st settings.SwitchState) (*Switcher, *fake) {
	f := &fake{st: st}
	s := New()
	s.settle, s.takeWait, s.doneWait = 60*time.Millisecond, 60*time.Millisecond, 200*time.Millisecond
	s.Log = log.New(io.Discard, "", 0)
	s.State = func() (settings.SwitchState, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.st, nil
	}
	s.Switch = func(p int) error {
		f.set(p)
		f.direct = append(f.direct, p)
		return nil
	}
	s.Fallback = func(p int) { f.fallback = append(f.fallback, p) }
	s.Show = func(title, sub string, _ time.Duration) { f.last = title + "|" + sub }
	return s, f
}

func TestWebServiceSwitches(t *testing.T) {
	s, f := newTest(state(1, 1, 2, 3, 4))
	var got []int
	done := make(chan struct{})
	go func() {
		defer close(done)
		p := s.Wait(5 * time.Second)
		got = append(got, p)
		f.set(p)
	}()
	s.Tap() // two quick taps: straight to computer 3
	<-s.taps
	s.Tap()
	s.round()
	<-done
	if !slices.Equal(got, []int{3}) || len(f.direct) != 0 || f.last != "Computer 3|Selected." {
		t.Fatalf("offered %v, direct %v, shown %q", got, f.direct, f.last)
	}
}

func TestWithoutWebService(t *testing.T) {
	s, f := newTest(state(1, 1, 2))
	s.round()
	if !slices.Equal(f.direct, []int{2}) || !slices.Equal(f.fallback, []int{2}) {
		t.Fatalf("direct %v, fallback %v", f.direct, f.fallback)
	}
}

// A web service that takes the choice and does nothing can't block the button.
func TestWebServiceStuck(t *testing.T) {
	s, f := newTest(state(1, 1, 2))
	go s.Wait(5 * time.Second)
	s.round()
	if !slices.Equal(f.direct, []int{2}) {
		t.Fatalf("direct %v", f.direct)
	}
}

func TestNothingToSwitchTo(t *testing.T) {
	s, f := newTest(state(1, 1))
	s.round()
	if len(f.direct) != 0 || f.last != "Computer 1|No other computer is connected." {
		t.Fatalf("direct %v, shown %q", f.direct, f.last)
	}
	s, f = newTest(state(1, 1, 2)) // two taps with two computers: once around
	s.Tap()
	s.round()
	if len(f.direct) != 0 || f.last != "Computer 1|Still selected." {
		t.Fatalf("direct %v, shown %q", f.direct, f.last)
	}
}

func TestWaitTimesOut(t *testing.T) {
	s, _ := newTest(state(1))
	if p := s.Wait(10 * time.Millisecond); p != 0 {
		t.Fatal(p)
	}
}

func TestShowsNames(t *testing.T) {
	st := state(1, 1, 2, 3)
	st.Names = []string{"", "Media server", "", ""}
	s, f := newTest(st)
	var shown []string
	s.Show = func(title, sub string, _ time.Duration) { shown = append(shown, title+"|"+sub) }
	s.round()
	s.round()
	want := []string{"Media server|Computer 2", "Media server|Selected.", "Computer 3|", "Computer 3|Selected."}
	if !slices.Equal(shown, want) {
		t.Fatalf("shown %q (switches %v)", shown, f.direct)
	}
}
