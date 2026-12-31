// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Relative mouse: a second mouse that sends movements instead of positions,
// for BIOS screens, games and systems that ignore the absolute pointer. It
// is a boot-protocol mouse, the only kind a BIOS has to support. Like
// virtual media it is added to the gadget only while a computer needs it,
// so the others see an unchanged device.

const relFunc = "hid.relative"

// Boot-protocol mouse (USB HID 1.11, Appendix B.2) with two more buttons
// and a wheel. Report: buttons(1) dx(1) dy(1) wheel(1), signed.
var RelativeDesc = []byte{
	0x05, 0x01, 0x09, 0x02, 0xa1, 0x01, // Generic Desktop, Mouse, Collection (Application)
	0x09, 0x01, 0xa1, 0x00, // Usage (Pointer), Collection (Physical)
	0x05, 0x09, 0x19, 0x01, 0x29, 0x05, 0x15, 0x00, 0x25, 0x01, // Buttons 1-5, 0..1
	0x95, 0x05, 0x75, 0x01, 0x81, 0x02, // 5 x 1 bit, Input (Data, Var, Abs)
	0x95, 0x01, 0x75, 0x03, 0x81, 0x03, // 3 bit padding
	0x05, 0x01, 0x09, 0x30, 0x09, 0x31, 0x09, 0x38, // X, Y, Wheel
	0x15, 0x81, 0x25, 0x7f, // Logical -127..127
	0x75, 0x08, 0x95, 0x03, 0x81, 0x06, // 3 x 8 bit, Input (Data, Var, Rel)
	0xc0, 0xc0,
}

// RelativePresent reports whether the gadget has the relative mouse.
func RelativePresent() bool {
	_, err := os.Lstat(filepath.Join(gadgetDir(), "configs/c.1", relFunc))
	return err == nil
}

// SetRelative adds or removes the relative mouse. The keyboard and mouse
// disconnect for about a second, unless nothing changes.
func SetRelative(on bool) error {
	if RelativePresent() == on {
		return nil
	}
	set := func(on bool) func(g string) error {
		return func(g string) error { return setRelative(g, on) }
	}
	return rebind(set(on), set(!on))
}

func setRelative(g string, on bool) error {
	cfg := filepath.Join(g, "configs/c.1")
	// The functions become USB interfaces in the order they were linked. An
	// attached image goes last again, so with and without the relative mouse
	// each interface number always means the same thing.
	storage := StorageAttached()
	if storage {
		if err := os.Remove(filepath.Join(cfg, msFunc)); err != nil {
			return err
		}
	}
	err := linkRelative(g, on)
	if storage {
		err = errors.Join(err, os.Symlink(filepath.Join(g, "functions", msFunc), filepath.Join(cfg, msFunc)))
	}
	if err != nil {
		return err
	}
	// Windows remembers the driver of each interface of a device it has seen.
	// Another serial number makes this another device, so interface 2 isn't
	// taken for the CD-ROM drive it was before.
	serial := "0"
	if on {
		serial = "1"
	}
	return os.WriteFile(filepath.Join(g, "strings/0x409/serialnumber"), []byte(serial), 0o644)
}

func linkRelative(g string, on bool) error {
	fn := filepath.Join(g, "functions", relFunc)
	link := filepath.Join(g, "configs/c.1", relFunc)
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !on {
		if err := os.Remove(fn); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", relFunc, err)
		}
		return nil
	}
	if err := os.MkdirAll(fn, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", relFunc, err)
	}
	for _, kv := range []struct {
		name string
		val  []byte
	}{
		{"protocol", []byte("2")}, // mouse
		{"subclass", []byte("1")}, // boot interface
		{"report_length", []byte("4")},
		{"no_out_endpoint", []byte("1")}, // a mouse receives nothing: saves an endpoint
		{"report_desc", RelativeDesc},
	} {
		if err := os.WriteFile(filepath.Join(fn, kv.name), kv.val, 0o644); err != nil {
			return fmt.Errorf("configfs %s: %w", kv.name, err)
		}
	}
	return os.Symlink(fn, link)
}

// RelativeReport builds the 4-byte relative mouse report.
func RelativeReport(buttons byte, dx, dy, wheel int8) []byte {
	return []byte{buttons & 0x1f, byte(dx), byte(dy), byte(wheel)}
}

// relReports limits how many reports one movement is split into.
const relReports = 8

// Relative moves the relative mouse by dx, dy with the given buttons and
// scrolls by wheel. A report holds at most 127 each way, so a longer
// movement is sent in equal steps. Without the relative mouse it does
// nothing.
func (d *Device) Relative(buttons byte, dx, dy int16, wheel int8) error {
	const most = relReports * 127
	x := min(most, max(-most, int(dx)))
	y := min(most, max(-most, int(dy)))
	n := max(1, (max(x, -x, y, -y)+126)/127)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = time.Now()
	if d.rel < 0 {
		return nil
	}
	change := buttons&0x1f != d.relButtons
	d.relButtons = buttons & 0x1f
	for i := 0; i < n; i++ {
		r := RelativeReport(d.relButtons, int8(x*(i+1)/n-x*i/n), int8(y*(i+1)/n-y*i/n), wheel)
		wheel = 0
		// Unlike a position, a lost movement isn't corrected by the next one,
		// so every report waits for the host. Not if it wasn't reading the
		// last time: with a sleeping computer the waits would add up.
		wait := changeWait
		if d.relIdle && !change {
			wait = 0
		}
		sent, err := writeWait(d.rel, r, wait)
		d.relIdle = !sent
		if err != nil || !sent {
			return err
		}
		change = false
	}
	return nil
}
