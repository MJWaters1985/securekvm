// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"image"
	"sync"
	"time"

	"skvmd/screen"
)

// display shows on the device's screen how far a start or an installation
// is. It draws beside the real work, which never waits for it: a screen that
// doesn't work must not keep a slot from starting.
type display struct {
	mu       sync.Mutex
	page     screen.Progress
	text     *image.RGBA // instead of page
	rotation int
	bar      *screen.Bar
}

var show = &display{bar: new(screen.Bar)}

// begin starts drawing.
func (d *display) begin() {
	d.starting()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log("screen: %v", r)
			}
		}()
		type state struct {
			page     screen.Progress
			text     *image.RGBA
			rotation int
		}
		var last state
		for ; ; time.Sleep(250 * time.Millisecond) {
			d.mu.Lock()
			now := state{d.page, d.text, d.rotation}
			now.page.Percent = d.bar.Percent()
			d.mu.Unlock()
			if now == last {
				continue
			}
			img := now.text
			if img == nil {
				img = screen.RoundProgress(now.page)
			}
			if err := screen.ShowOnce(img, now.rotation); err != nil {
				log("screen: %v", err)
				return
			}
			last = now
		}
	}()
}

func (d *display) set(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

// starting is the page for an ordinary start.
func (d *display) starting() {
	d.set(func() {
		d.page, d.text, d.bar = screen.Starting(0), nil, new(screen.Bar)
		d.bar.Step(screen.BootAttached, 6500*time.Millisecond) // reading the flash's tables, measured
	})
}

// installing is the page for an installation, which goes on where it was.
func (d *display) installing(status string) {
	d.set(func() {
		if d.page.Title != "Installing" {
			d.bar = new(screen.Bar)
		}
		d.page, d.text = screen.Progress{Title: "Installing", Status: status, Note: "Keep it plugged in"}, nil
	})
}

// replacing is the page while a new start program is put in place.
func (d *display) replacing(status string) {
	d.set(func() {
		if d.page.Title != "Updating" {
			d.bar = new(screen.Bar)
			d.bar.Step(35, 8*time.Second)
		}
		d.page, d.text = screen.Progress{Title: "Updating", Status: status, Note: "Don't unplug it"}, nil
	})
}

func (d *display) step(to int, usual time.Duration) { d.set(func() { d.bar.Step(to, usual) }) }

// part puts the bar between from and to.
func (d *display) part(from, to int, done float64) {
	d.set(func() { d.bar.Set(from + int(float64(to-from)*done)) })
}

func (d *display) rotate(deg int) { d.set(func() { d.rotation = deg }) }

func (d *display) message(title, text string) {
	d.set(func() { d.text = screen.RoundMessage(title, text) })
}
