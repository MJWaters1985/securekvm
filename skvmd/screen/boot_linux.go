// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"errors"
	"image"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// ShowOnce draws one page on the round screen and leaves it there for the
// next program. It returns fs.ErrPermission (EACCES) if another program has
// the screen.
func ShowOnce(page *image.RGBA, rotation int) error {
	d, err := Open()
	if err != nil {
		return err
	}
	defer d.Close()
	if w, h := d.Size(); w != RoundSize || h != RoundSize {
		return errors.New("not a round screen")
	}
	if err := d.Show(RoundToPanel(page, rotation)); err != nil {
		return err
	}
	return d.Keep()
}

// BootProgress moves the start-up page's bar from the kernel's start until
// skvmd privd takes the screen. rotation is asked again and again.
func BootProgress(rotation func() int) error {
	exists := func(p string) func() bool {
		return func() bool { _, err := os.Stat(p); return err == nil }
	}
	steps := []struct {
		to    int
		usual time.Duration // measured on the device
		done  func() bool
	}{
		{BootData, 1200 * time.Millisecond, exists("/data/skvmd")},
		{BootWifi, 5 * time.Second, exists("/run/wpa_supplicant.pid")},
		{BootNetwork, 7 * time.Second, exists("/run/chrony/chronyd.pid")},
	}
	var b Bar
	b.Set(BootKernel)
	i, last := 0, -1
	b.Step(steps[0].to, steps[0].usual)
	// Whatever is wrong if privd isn't there by then, this can't help.
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		for i < len(steps) && steps[i].done() {
			b.Set(steps[i].to)
			if i++; i < len(steps) {
				b.Step(steps[i].to, steps[i].usual)
			}
		}
		p := b.Percent()
		if p == last && i == len(steps) {
			return nil // privd starts next, with the bar where it is
		} else if p == last {
			continue
		}
		if err := ShowOnce(RoundProgress(Starting(p)), rotation()); errors.Is(err, unix.EACCES) {
			return nil // privd has it
		} else if err != nil {
			return err
		}
		last = p
	}
	return nil
}
