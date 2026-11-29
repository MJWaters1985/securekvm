// SPDX-License-Identifier: GPL-2.0-only

// Package hid presents a USB keyboard and absolute-pointer mouse to the
// managed computer (Linux USB gadget, configfs) and sends input reports.
//
// Only HID functions are exposed: no mass storage, network, serial, audio or
// video, so the managed computer (treated as untrusted) sees nothing else.
package hid

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// Boot-protocol keyboard (USB HID 1.11, Appendix B.1): modifiers byte,
// reserved byte, six key slots (usages 0x00-0x65), 5 LED output bits.
var KeyboardDesc = []byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, // Usage Page (Generic Desktop), Usage (Keyboard), Collection (Application)
	0x05, 0x07, 0x19, 0xe0, 0x29, 0xe7, 0x15, 0x00, 0x25, 0x01, // Modifier usages E0-E7, 0..1
	0x75, 0x01, 0x95, 0x08, 0x81, 0x02, // 8 x 1 bit, Input (Data, Var, Abs)
	0x95, 0x01, 0x75, 0x08, 0x81, 0x03, // 1 x 8 bit reserved, Input (Const)
	0x95, 0x05, 0x75, 0x01, 0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02, // 5 LEDs, Output
	0x95, 0x01, 0x75, 0x03, 0x91, 0x03, // 3 bit padding, Output (Const)
	0x95, 0x06, 0x75, 0x08, 0x15, 0x00, 0x25, 0x65, // 6 x 8 bit, 0..101
	0x05, 0x07, 0x19, 0x00, 0x29, 0x65, 0x81, 0x00, // Key usages 0-101, Input (Data, Array)
	0xc0, // End Collection
}

// Absolute pointer: 5 buttons, X/Y 0..32767, relative wheel -127..127.
// Report: buttons(1) X(2, LE) Y(2, LE) wheel(1) = 6 bytes.
var MouseDesc = []byte{
	0x05, 0x01, 0x09, 0x02, 0xa1, 0x01, // Generic Desktop, Mouse, Collection (Application)
	0x09, 0x01, 0xa1, 0x00, // Usage (Pointer), Collection (Physical)
	0x05, 0x09, 0x19, 0x01, 0x29, 0x05, 0x15, 0x00, 0x25, 0x01, // Buttons 1-5, 0..1
	0x95, 0x05, 0x75, 0x01, 0x81, 0x02, // 5 x 1 bit, Input (Data, Var, Abs)
	0x95, 0x01, 0x75, 0x03, 0x81, 0x03, // 3 bit padding
	0x05, 0x01, 0x09, 0x30, 0x09, 0x31, // X, Y
	0x16, 0x00, 0x00, 0x26, 0xff, 0x7f, // Logical 0..32767
	0x75, 0x10, 0x95, 0x02, 0x81, 0x02, // 2 x 16 bit, Input (Data, Var, Abs)
	0x09, 0x38, 0x15, 0x81, 0x25, 0x7f, // Wheel, -127..127
	0x75, 0x08, 0x95, 0x01, 0x81, 0x06, // 1 x 8 bit, Input (Data, Var, Rel)
	0xc0, 0xc0,
}

const (
	configfsRoot = "/sys/kernel/config"
	gadgetName   = "skvm"
	MaxAbs       = 32767
)

// Setup creates (or reuses) the configfs gadget with the keyboard and mouse
// functions and binds it to the first UDC. Idempotent across restarts.
func Setup() error {
	if err := ensureConfigfs(); err != nil {
		return err
	}
	g := filepath.Join(configfsRoot, "usb_gadget", gadgetName)
	if udc, err := os.ReadFile(filepath.Join(g, "UDC")); err == nil && strings.TrimSpace(string(udc)) != "" {
		return nil // already set up and bound
	}
	udcs, err := os.ReadDir("/sys/class/udc")
	if err != nil || len(udcs) == 0 {
		return errors.New("no USB device controller (UDC) found")
	}

	w := func(path, val string) error {
		if err := os.WriteFile(filepath.Join(g, path), []byte(val), 0o644); err != nil {
			return fmt.Errorf("configfs %s: %w", path, err)
		}
		return nil
	}
	wb := func(path string, val []byte) error {
		if err := os.WriteFile(filepath.Join(g, path), val, 0o644); err != nil {
			return fmt.Errorf("configfs %s: %w", path, err)
		}
		return nil
	}
	for _, d := range []string{"", "strings/0x409", "configs/c.1", "configs/c.1/strings/0x409",
		"functions/hid.keyboard", "functions/hid.mouse"} {
		if err := os.MkdirAll(filepath.Join(g, d), 0o755); err != nil {
			return err
		}
	}
	steps := []error{
		w("idVendor", "0x1d6b"),  // Linux Foundation
		w("idProduct", "0x0104"), // Multifunction Composite Gadget
		w("bcdDevice", "0x0100"),
		w("bcdUSB", "0x0200"),
		w("strings/0x409/manufacturer", "securekvm"),
		w("strings/0x409/product", "securekvm keyboard and mouse"),
		w("strings/0x409/serialnumber", "0"),
		w("configs/c.1/strings/0x409/configuration", "HID"),
		w("configs/c.1/MaxPower", "100"),

		w("functions/hid.keyboard/protocol", "1"),
		w("functions/hid.keyboard/subclass", "1"),
		w("functions/hid.keyboard/report_length", "8"),
		wb("functions/hid.keyboard/report_desc", KeyboardDesc),

		w("functions/hid.mouse/protocol", "0"),
		w("functions/hid.mouse/subclass", "0"),
		w("functions/hid.mouse/report_length", "6"),
		wb("functions/hid.mouse/report_desc", MouseDesc),
	}
	for _, e := range steps {
		if e != nil {
			return e
		}
	}
	for _, f := range []string{"hid.keyboard", "hid.mouse"} {
		link := filepath.Join(g, "configs/c.1", f)
		if _, err := os.Lstat(link); errors.Is(err, os.ErrNotExist) {
			if err := os.Symlink(filepath.Join(g, "functions", f), link); err != nil {
				return err
			}
		}
	}
	return w("UDC", udcs[0].Name())
}

func ensureConfigfs() error {
	if _, err := os.Stat(filepath.Join(configfsRoot, "usb_gadget")); err == nil {
		return nil
	}
	if err := syscall.Mount("none", configfsRoot, "configfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount configfs: %w", err)
	}
	return nil
}

// Device writes reports to the gadget's /dev/hidgN nodes. Safe for concurrent use.
type Device struct {
	mu    sync.Mutex
	kbd   *os.File
	mouse *os.File

	mods    byte
	keys    []byte // pressed non-modifier usages, max 6, in press order
	buttons byte
	x, y    uint16
}

// Open finds the keyboard and mouse nodes. The gadget creates hidg0 for the
// first linked function (keyboard) and hidg1 for the second (mouse).
func Open() (*Device, error) {
	open := func(p string) (*os.File, error) {
		return os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	}
	k, err := open("/dev/hidg0")
	if err != nil {
		return nil, err
	}
	m, err := open("/dev/hidg1")
	if err != nil {
		k.Close()
		return nil, err
	}
	return &Device{kbd: k, mouse: m}, nil
}

// write sends a report; if the host is not reading (asleep, unplugged) the
// report is dropped rather than blocking.
func write(f *os.File, b []byte) error {
	_, err := f.Write(b)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.ESHUTDOWN) {
		return nil
	}
	return err
}

// KeyboardReport builds the 8-byte boot keyboard report.
func KeyboardReport(mods byte, keys []byte) []byte {
	r := make([]byte, 8)
	r[0] = mods
	copy(r[2:], keys)
	return r
}

// MouseReport builds the 6-byte absolute pointer report.
func MouseReport(buttons byte, x, y uint16, wheel int8) []byte {
	return []byte{buttons & 0x1f, byte(x), byte(x >> 8), byte(y), byte(y >> 8), byte(wheel)}
}

// Key presses or releases a HID usage (0x04-0x65 keys, 0xE0-0xE7 modifiers).
func (d *Device) Key(usage byte, down bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case usage >= 0xe0 && usage <= 0xe7:
		bit := byte(1) << (usage - 0xe0)
		if down {
			d.mods |= bit
		} else {
			d.mods &^= bit
		}
	case usage >= 0x04 && usage <= 0x65:
		i := indexOf(d.keys, usage)
		switch {
		case down && i < 0 && len(d.keys) < 6:
			d.keys = append(d.keys, usage)
		case !down && i >= 0:
			d.keys = append(d.keys[:i], d.keys[i+1:]...)
		default:
			return nil // repeat press, unknown release, or rollover limit
		}
	default:
		return fmt.Errorf("unsupported key usage 0x%02x", usage)
	}
	return write(d.kbd, KeyboardReport(d.mods, d.keys))
}

// Pointer moves the pointer to (x, y) in 0..MaxAbs with the given buttons
// and scrolls by wheel.
func (d *Device) Pointer(buttons byte, x, y uint16, wheel int8) error {
	if x > MaxAbs {
		x = MaxAbs
	}
	if y > MaxAbs {
		y = MaxAbs
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.buttons, d.x, d.y = buttons&0x1f, x, y
	return write(d.mouse, MouseReport(d.buttons, x, y, wheel))
}

// ReleaseAll releases every key and button (on disconnect or focus loss), so
// nothing stays stuck down on the managed computer.
func (d *Device) ReleaseAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mods, d.keys, d.buttons = 0, nil, 0
	_ = write(d.kbd, KeyboardReport(0, nil))
	_ = write(d.mouse, MouseReport(0, d.x, d.y, 0))
}

// Close closes the device nodes.
func (d *Device) Close() {
	d.kbd.Close()
	d.mouse.Close()
}

func indexOf(b []byte, v byte) int {
	for i, x := range b {
		if x == v {
			return i
		}
	}
	return -1
}
