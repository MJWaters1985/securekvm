// SPDX-License-Identifier: GPL-2.0-only

// Package hid presents a USB keyboard and absolute-pointer mouse to the
// managed computer (Linux USB gadget, configfs) and sends input reports.
//
// Only HID functions are exposed, plus a read-only mass-storage function
// while virtual media is attached (storage.go): no network, serial, audio or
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
	"time"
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
		w("strings/0x409/manufacturer", "SecureKVM"),
		w("strings/0x409/product", "SecureKVM keyboard and mouse"),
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
//
// The nodes are used through raw, non-blocking file descriptors, not
// os.File: Go would register an os.File with its epoll poller, and f_hid
// re-initialises its wait queue when the gadget is re-bound, so removing
// that registration afterwards corrupts kernel memory (a BUG in
// list_del, seen on the RM1PE). The descriptors are also closed before
// every re-bind (Suspend) and opened again afterwards (Resume).
type Device struct {
	mu    sync.Mutex
	kbd   int // -1 while suspended
	mouse int
	rel   int // the relative mouse (relative.go), -1 while there is none

	mods    byte
	keys    []byte // pressed non-modifier usages, max 6, in press order
	buttons byte
	x, y    uint16
	last    time.Time // the last input, or the last Jiggle

	relButtons byte
	relIdle    bool // the host didn't take the last relative report
}

// Open finds the keyboard and mouse nodes. The gadget creates hidg0 for the
// first linked function (keyboard) and hidg1 for the second (mouse); hidg2
// is the relative mouse, if it was added.
func Open() (*Device, error) {
	k, m, rel, err := openNodes()
	if err != nil {
		return nil, err
	}
	// Until the first movement the pointer counts as centred: in a corner it
	// could set off the computer's corner actions.
	return &Device{kbd: k, mouse: m, rel: rel, x: MaxAbs / 2, y: MaxAbs / 2, last: time.Now()}, nil
}

func openNodes() (k, m, rel int, err error) {
	const flags = syscall.O_WRONLY | syscall.O_NONBLOCK | syscall.O_CLOEXEC | syscall.O_NOCTTY
	fds := [3]int{-1, -1, -1}
	for i := range fds {
		path := fmt.Sprintf("/dev/hidg%d", i)
		if fds[i], err = syscall.Open(path, flags, 0); err == nil {
			continue
		}
		fds[i] = -1
		if i == 2 && errors.Is(err, syscall.ENOENT) {
			break // no relative mouse
		}
		for _, fd := range fds[:i] {
			syscall.Close(fd)
		}
		return -1, -1, -1, fmt.Errorf("%s: %w", path, err)
	}
	return fds[0], fds[1], fds[2], nil
}

// Suspend closes the device nodes before the gadget is re-bound (which
// deletes and recreates them). Reports sent while suspended are dropped.
func (d *Device) Suspend() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
}

func (d *Device) closeLocked() {
	for _, fd := range []*int{&d.kbd, &d.mouse, &d.rel} {
		if *fd >= 0 {
			syscall.Close(*fd)
		}
		*fd = -1
	}
}

// Resume opens the recreated nodes after a re-bind. The host forgets
// pressed keys when the device re-enumerates, so the local state is
// cleared too.
func (d *Device) Resume() error {
	var k, m, rel int
	var err error
	for i := 0; i < 20; i++ { // the nodes reappear as the functions bind
		if k, m, rel, err = openNodes(); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("reopen keyboard/mouse: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
	d.kbd, d.mouse, d.rel = k, m, rel
	d.mods, d.keys, d.buttons = 0, nil, 0
	d.relButtons, d.relIdle = 0, false
	return nil
}

// write sends a report; if the host is not reading (asleep, unplugged) or
// the device is suspended, the report is dropped rather than blocking.
func write(fd int, b []byte) error {
	if fd < 0 {
		return nil
	}
	_, err := syscall.Write(fd, b)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.ESHUTDOWN) {
		return nil
	}
	return err
}

// changeWait is how long a report that changes a key or button waits for the
// host to take the one before it.
const changeWait = 20 * time.Millisecond

// writeChange sends a report that must not get lost if the host is reading.
// f_hid holds one report at a time, and a press and its release can arrive
// together over a network: a lost release would leave the key or button down.
func writeChange(fd int, b []byte) error {
	_, err := writeWait(fd, b, changeWait)
	return err
}

// writeWait tries for up to wait, at least once, and says whether the report
// was sent.
func writeWait(fd int, b []byte, wait time.Duration) (sent bool, err error) {
	if fd < 0 {
		return false, nil
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(time.Millisecond) {
		_, err := syscall.Write(fd, b)
		if !errors.Is(err, syscall.EAGAIN) || time.Now().After(deadline) {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.ESHUTDOWN) {
				return false, nil // not reading: dropped, as in write
			}
			return err == nil, err
		}
	}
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
	d.last = time.Now()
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
	return writeChange(d.kbd, KeyboardReport(d.mods, d.keys))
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
	d.last = time.Now()
	send := write
	if buttons&0x1f != d.buttons {
		send = writeChange
	}
	d.buttons, d.x, d.y = buttons&0x1f, x, y
	return send(d.mouse, MouseReport(d.buttons, x, y, wheel))
}

const (
	jiggleStep  = 40 // about 2 pixels of a 1920 pixel wide screen
	jigglePause = 50 * time.Millisecond
)

// Jiggle moves the pointer a little and back, so the managed computer sees
// activity and stays awake. It does nothing if there was input within idle,
// or while a key or button is held. relative: with the relative mouse.
func (d *Device) Jiggle(idle time.Duration, relative bool) (moved bool, err error) {
	d.mu.Lock()
	if time.Since(d.last) < idle || d.mods != 0 || len(d.keys) > 0 || d.buttons != 0 || d.relButtons != 0 {
		d.mu.Unlock()
		return false, nil
	}
	d.last = time.Now()
	if relative {
		err = writeChange(d.rel, RelativeReport(0, 2, 0, 0))
	} else {
		x := d.x + jiggleStep
		if x > MaxAbs {
			x = d.x - jiggleStep
		}
		err = write(d.mouse, MouseReport(0, x, d.y, 0))
	}
	d.mu.Unlock()
	if err != nil {
		return false, err
	}
	time.Sleep(jigglePause)
	d.mu.Lock()
	defer d.mu.Unlock()
	if relative {
		return true, writeChange(d.rel, RelativeReport(d.relButtons, -2, 0, 0))
	}
	// Input that came in meanwhile set its own position, which this repeats.
	return true, writeChange(d.mouse, MouseReport(d.buttons, d.x, d.y, 0))
}

// ReleaseAll releases every key and button (on disconnect or focus loss), so
// nothing stays stuck down on the managed computer.
func (d *Device) ReleaseAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mods, d.keys, d.buttons, d.relButtons = 0, nil, 0, 0
	_ = writeChange(d.kbd, KeyboardReport(0, nil))
	_ = writeChange(d.mouse, MouseReport(0, d.x, d.y, 0))
	_ = writeChange(d.rel, RelativeReport(0, 0, 0, 0))
}

// Close closes the device nodes.
func (d *Device) Close() { d.Suspend() }

func indexOf(b []byte, v byte) int {
	for i, x := range b {
		if x == v {
			return i
		}
	}
	return -1
}
