// SPDX-License-Identifier: GPL-2.0-only

// Package portbutton changes the managed computer with taps on the
// GL-RM4PE's front button.
package portbutton

import (
	"errors"
	"fmt"
	"log"
	"time"

	"skvmd/settings"
)

const (
	// settle is how long after the last tap the choice counts. Taps in
	// between move on, so going from computer 1 to 3 does not connect the
	// keyboard to computer 2 on the way.
	settle = 700 * time.Millisecond
	// takeWait is how long the web service has to take a choice (it always
	// waits for one while it runs), doneWait how long to carry it out. After
	// that the switch is made here, so the button also works without it.
	takeWait = time.Second
	doneWait = 8 * time.Second

	shown = 2 * time.Second // how long the front display shows the choice
)

// Switcher follows the taps. Its fields are set once, before Run.
type Switcher struct {
	State  func() (settings.SwitchState, error)
	Switch func(port int) error // moves the switch itself
	// Show puts a message on the front display.
	Show func(title, sub string, d time.Duration)
	// Fallback is called after a switch without the web service.
	Fallback func(port int)
	Log      *log.Logger

	settle, takeWait, doneWait time.Duration
	taps                       chan struct{}
	offers                     chan int
}

// New makes a Switcher.
func New() *Switcher {
	return &Switcher{settle: settle, takeWait: takeWait, doneWait: doneWait,
		taps: make(chan struct{}, 8), offers: make(chan int)}
}

// Tap is one tap on the button.
func (s *Switcher) Tap() {
	select {
	case s.taps <- struct{}{}:
	default: // far more taps than there are computers
	}
}

// Wait returns the next choice for the web service to carry out, or 0 after
// d without one. The web service switches so that it can first stop what it
// is typing on the old computer.
func (s *Switcher) Wait(d time.Duration) int {
	select {
	case port := <-s.offers:
		return port
	case <-time.After(d):
		return 0
	}
}

// Next is the port after from that has a computer (video or USB connected),
// or from if no other has.
func Next(st settings.SwitchState, from int) int {
	n := len(st.Ports)
	for i := 1; i < n; i++ {
		p := st.Ports[(from-1+i)%n]
		if p.HDMI || p.USB {
			return p.Port
		}
	}
	return from
}

// Run handles taps for as long as the program runs.
func (s *Switcher) Run() {
	for range s.taps {
		s.round()
	}
}

// round handles one tap and those that follow it closely.
func (s *Switcher) round() {
	st, err := s.State()
	if err != nil || !st.Present || st.Port < 1 || st.Port > len(st.Ports) {
		s.Log.Printf("front button: port switch: %v", err)
		s.Show("Can't switch computers", "The port switch does not answer.", shown)
		return
	}
	port := Next(st, st.Port)
	if port == st.Port {
		s.Show(title(st, port), "No other computer is connected.", shown)
		return
	}
	for more := true; more; {
		s.Show(title(st, port), number(st, port), s.settle+s.takeWait+s.doneWait)
		select {
		case <-s.taps:
			port = Next(st, port)
		case <-time.After(s.settle):
			more = false
		}
	}
	if port == st.Port { // once around
		s.Show(title(st, port), "Still selected.", shown)
		return
	}
	if err := s.move(port); err != nil {
		s.Log.Printf("front button: %v", err)
		s.Show("Can't switch computers", "Try again, or use the web page.", shown)
		return
	}
	s.Show(title(st, port), "Selected.", shown)
}

// title is what the front display calls a computer; number says which port
// a named one is on.
func title(st settings.SwitchState, port int) string { return settings.ComputerName(st.Names, port) }

func number(st settings.SwitchState, port int) string {
	if n := fmt.Sprintf("Computer %d", port); n != title(st, port) {
		return n
	}
	return ""
}

func (s *Switcher) move(port int) error {
	select {
	case s.offers <- port:
		for end := time.Now().Add(s.doneWait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if st, err := s.State(); err == nil && st.Port == port {
				return nil
			}
		}
		s.Log.Printf("front button: the web service did not switch to computer %d", port)
	case <-time.After(s.takeWait):
	}
	if s.Switch == nil {
		return errors.New("no port switch")
	}
	if err := s.Switch(port); err != nil {
		return err
	}
	if s.Fallback != nil {
		s.Fallback(port)
	}
	return nil
}
