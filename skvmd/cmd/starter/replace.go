// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"skvmd/flash"
	"skvmd/slots"
	"skvmd/update"
)

// Replacing this program. The firmware leaves a signed file in a flash volume
// of its own, after the owner confirmed it on the screen (skvmd/startcmd.go).
//
//  1. The program in the flash checks the file and starts what is in it from
//     memory, once. If that hangs or crashes, the watchdog brings back the
//     old one, which is still in its place and drops the file.
//  2. The new one, running from memory, makes sure that it can read a slot
//     and load its kernel. Only then does it write itself to the flash, and
//     it goes on trying for as long as it runs if the flash refuses.
//  3. It restarts. Now the bootloader starts the new one, which starts the
//     same slot as before.
//
// Only losing power during the write in step 2 leaves nothing to start; then
// the device has to be recovered over USB.

const (
	startFrom  = "/proc/device-tree/chosen/skvm,start-from"
	fromFlash  = "skvm-start-from:flash."
	fromMem    = "skvm-start-from:memory"
	numberFile = "/etc/start-index"
)

// Replaced in the emulator, where nothing can be handed over.
var (
	restart  = func() { reboot(syscall.LINUX_REBOOT_CMD_RESTART) }
	handOver = func() error { return reboot(syscall.LINUX_REBOOT_CMD_KEXEC) }
	inMemory = func() bool {
		b, _ := os.ReadFile(startFrom)
		return strings.TrimRight(string(b), "\x00") == fromMem
	}
	loadKernel = load
	// number is this program's number (keys/start-index).
	number = func() int {
		b, _ := os.ReadFile(numberFile)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
)

// forMemory marks an image as started from memory. The mark is in its device
// tree, at the image's end and not compressed.
func forMemory(image []byte) ([]byte, error) {
	if bytes.Count(image, []byte(fromFlash)) != 1 {
		return nil, errors.New("it can't be started from memory")
	}
	return bytes.Replace(image, []byte(fromFlash), []byte(fromMem), 1), nil
}

// replace does what is due of a replacement. It returns when a slot can be
// started.
func replace(s *slots.State, p update.Policy, feed func()) {
	p.Rollback = number()
	r := s.Replace
	if inMemory() {
		// Never start a slot from here: what runs is not what is in the flash.
		if r != nil && r.Phase == slots.ReplaceTried {
			show.replacing("Checking the start program")
			took, err := settle(s, p, feed)
			if err != nil {
				giveUp(s, err)
			} else {
				r.Phase, r.Note = slots.ReplaceWritten, fmt.Sprintf("written in %.1f s", took.Seconds())
				if err := s.Save(); err != nil {
					log("%v", err) // the next start finds it in its place
				}
			}
		}
		restart()
		return
	}
	if s.Start != p.Rollback {
		s.Start = p.Rollback
		if err := s.Save(); err != nil {
			log("%v", err)
		}
	}
	if r == nil {
		return
	}
	switch r.Phase {
	case slots.ReplaceReady:
		show.replacing("Checking the start program")
		giveUp(s, tryNew(s, p, feed)) // it returns only if it failed
		show.starting()
	case slots.ReplaceTried, slots.ReplaceWritten:
		image, err := readNew(s, p, feed)
		if err == nil {
			var in bool
			if in, err = inPlace(image); err == nil && !in {
				err = errors.New("the new one did not start, or did not finish")
			}
		}
		if err != nil {
			giveUp(s, err)
			return
		}
		r.Phase = slots.ReplaceDone
		log("the start program was replaced; this is number %d", p.Rollback)
		finish(s)
	}
}

// giveUp drops the file; the old program stays.
func giveUp(s *slots.State, err error) {
	log("replacing the start program: %v", err)
	s.Replace.Phase, s.Replace.Note = slots.ReplaceFailed, err.Error()
	finish(s)
}

func finish(s *slots.State) {
	if err := s.Save(); err != nil {
		log("%v", err)
	}
	if err := slots.ClearStart(); err != nil {
		log("%v", err)
	}
}

// readNew checks the file in the volume and returns its image.
func readNew(s *slots.State, p update.Policy, feed func()) ([]byte, error) {
	f, err := slots.OpenStart()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, image, err := update.OpenStartNoClock(&feeding{r: f, feed: feed}, p)
	if err != nil {
		return nil, err
	}
	if b.Digest != s.Replace.Digest {
		return nil, errors.New("the stored file is not the one that was confirmed")
	}
	feed()
	return image, nil
}

// tryNew starts the new program from memory. It returns only if it can't.
func tryNew(s *slots.State, p update.Policy, feed func()) error {
	image, err := readNew(s, p, feed)
	if err != nil {
		return err
	}
	if _, err := flash.BootImage(image); err != nil {
		return err
	}
	if image, err = forMemory(image); err != nil {
		return err
	}
	if err := loadKernel(image); err != nil {
		return err
	}
	s.Replace.Phase = slots.ReplaceTried
	if err := s.Save(); err != nil {
		return err // or it could be started for ever
	}
	log("starting the new start program from memory")
	feed()
	return fmt.Errorf("not started: %w", handOver())
}

// settle runs in the new program: it proves that it can do its work, then
// writes itself to the flash.
func settle(s *slots.State, p update.Policy, feed func()) (time.Duration, error) {
	image, err := readNew(s, p, feed)
	if err != nil {
		return 0, err
	}
	if image, err = flash.BootImage(image); err != nil {
		return 0, err
	}
	f, err := slots.OpenSlot(s.Preferred)
	if err != nil {
		return 0, err
	}
	_, kernel, err := update.OpenBoot(&feeding{r: f, feed: feed}, p, "boot-"+slots.Name(s.Preferred)+".img")
	f.Close()
	if err == nil {
		feed()
		err = loadKernel(kernel)
	}
	if err != nil {
		return 0, fmt.Errorf("the new one can't start slot %s: %w", slots.Name(s.Preferred), err)
	}
	r, err := flash.Open(partRecovery, true)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	r.MarkBad = true
	old, err := flash.ReadBootImage(r.Reader())
	if err != nil {
		return 0, fmt.Errorf("the one in the flash: %w", err)
	}
	show.replacing("Writing the start program")
	return writeOver(r, image, old, feed, func() { time.Sleep(2 * time.Second) })
}

type bootArea interface {
	WriteHeadLast(data []byte, step func()) error
}

// writeOver writes image. From here on, stopping would leave nothing to
// start: it returns only when image or, after several failures, old is in
// place.
func writeOver(a bootArea, image, old []byte, feed, pause func()) (time.Duration, error) {
	const block = 256 << 10
	// Attempts with each, in turn: enough to get past the blocks that
	// flash.Part marks bad, which takes two failures for each.
	const turns = 8
	for n := 0; ; n++ {
		isNew := n/turns%2 == 0
		data := image
		if !isNew {
			data = old
		}
		blocks, began := 0, time.Now()
		err := a.WriteHeadLast(data, func() {
			feed()
			blocks++
			show.part(40, 90, min(1, float64(blocks*block)/float64(len(data))))
		})
		if err == nil && isNew {
			return time.Since(began), nil
		}
		if err == nil {
			return 0, errors.New("the flash did not take it; the old one was put back")
		}
		log("writing the start program (new: %v), attempt %d: %v", isNew, n+1, err)
		feed()
		pause()
		feed()
	}
}

// inPlace reports whether the flash has exactly this image.
func inPlace(image []byte) (bool, error) {
	want, err := flash.BootImage(image)
	if err != nil {
		return false, err
	}
	r, err := flash.Open(partRecovery, false)
	if err != nil {
		return false, err
	}
	defer r.Close()
	have := make([]byte, len(want))
	if _, err := io.ReadFull(r.Reader(), have); err != nil {
		return false, err
	}
	return bytes.Equal(have, want), nil
}
