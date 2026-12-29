// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"fmt"
	"log"
	"os"
	"syscall"

	"skvmd/screen"
	"skvmd/settings"
	"skvmd/slots"
)

// slotCmd: skvmd slot [ok | leave], for skvm-update on the GL-RMQ1.
//
//	skvmd slot        print the running slot and what the start program knows
//	skvmd slot ok     the running slot works: use it from now on
//	skvmd slot leave  the running slot doesn't work: start the other one
func slotCmd(args []string) {
	defer lockSlots()()
	run := slots.Running()
	s, err := slots.Load()
	if err != nil {
		fatal(err)
	}
	if run < 0 {
		fatal(fmt.Errorf("can't tell which slot is running"))
	}
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "ok":
		if s.Preferred == run && s.Slot[run] == (slots.Slot{}) {
			break // nothing to write
		}
		s.Last = run
		s.Works()
		err = s.Save()
	case len(args) == 1 && args[0] == "leave":
		s.Slot[run].Tries = slots.MaxTries
		s.Slot[run].Note = "failed its own check"
		s.Try(1 - run)
		err = s.Save()
	default:
		fmt.Fprintln(os.Stderr, "usage: skvmd slot [ok|leave]")
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
	fmt.Printf("running %s, preferred %s\n", slots.Name(run), slots.Name(s.Preferred))
	for i, x := range s.Slot {
		fmt.Printf("slot %s: %d of %d attempts used %s\n", slots.Name(i), x.Tries, slots.MaxTries, x.Note)
	}
}

// lockSlots keeps the slot state to one program at a time (it is read,
// changed and written back). The returned function ends that.
func lockSlots() func() {
	f, err := os.OpenFile("/run/securekvm-slots.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	return func() { f.Close() }
}

// bootProgress shows the start-up page until privd does.
func bootProgress() {
	if settings.System().Board != "rmq1" {
		return
	}
	rotation := 0
	if s, err := slots.Load(); err == nil {
		rotation = s.Rotation
	}
	if err := screen.BootProgress(func() int { return rotation }); err != nil {
		fatal(err)
	}
}

// saveRotation tells the start program which way up the screen is.
func saveRotation(logger *log.Logger) {
	defer lockSlots()()
	s, err := slots.Load()
	if err != nil {
		logger.Printf("screen rotation for the start: %v", err)
		return
	}
	if r := settings.Screen().Rotation; s.Rotation != r {
		s.Rotation = r
		if err := s.Save(); err != nil {
			logger.Printf("screen rotation for the start: %v", err)
		}
	}
}
