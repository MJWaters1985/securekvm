// SPDX-License-Identifier: GPL-2.0-only

// Package button reads a push button on a GPIO line and reports a long
// hold. On the RM1PE the reset button is GPIO5 line 28, low while pressed;
// the kernel's gpio-keys driver only sees its edges, so the level is read
// here through the GPIO character device.
package button

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Linux GPIO uAPI v1 (include/uapi/linux/gpio.h).
const (
	gpioMaxLines   = 64
	handleInput    = 1 << 0
	ioctlChipInfo  = 0x8044b401 // GPIO_GET_CHIPINFO_IOCTL
	ioctlLineReq   = 0xc16cb403 // GPIO_GET_LINEHANDLE_IOCTL
	ioctlGetValues = 0xc040b408 // GPIOHANDLE_GET_LINE_VALUES_IOCTL
)

type chipInfo struct {
	Name  [32]byte
	Label [32]byte
	Lines uint32
}

type handleRequest struct {
	LineOffsets   [gpioMaxLines]uint32
	Flags         uint32
	DefaultValues [gpioMaxLines]uint8
	ConsumerLabel [32]byte
	Lines         uint32
	Fd            int32
}

type handleData struct {
	Values [gpioMaxLines]uint8
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// Spec names the line: "<chip label>:<line>", e.g. "gpio5:28".
type Spec struct {
	Chip string
	Line uint32
}

// ParseSpec parses "gpio5:28".
func ParseSpec(s string) (Spec, error) {
	chip, line, ok := strings.Cut(s, ":")
	n, err := strconv.ParseUint(line, 10, 32)
	if !ok || chip == "" || err != nil {
		return Spec{}, fmt.Errorf("button: %q: want chip:line", s)
	}
	return Spec{Chip: chip, Line: uint32(n)}, nil
}

// Button is one input line, pressed while low.
type Button struct{ handle *os.File }

// Open claims the line as an input.
func Open(s Spec) (*Button, error) {
	paths, _ := filepath.Glob("/dev/gpiochip*")
	for _, p := range paths {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		var ci chipInfo
		if ioctl(f.Fd(), ioctlChipInfo, unsafe.Pointer(&ci)) != nil ||
			string(bytes.TrimRight(ci.Label[:], "\x00")) != s.Chip {
			f.Close()
			continue
		}
		var rq handleRequest
		rq.LineOffsets[0] = s.Line
		rq.Lines = 1
		rq.Flags = handleInput
		copy(rq.ConsumerLabel[:], "skvmd-button")
		err = ioctl(f.Fd(), ioctlLineReq, unsafe.Pointer(&rq))
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("button: request line %d: %w", s.Line, err)
		}
		if rq.Fd <= 0 {
			return nil, errors.New("button: no line handle")
		}
		return &Button{handle: os.NewFile(uintptr(rq.Fd), "button")}, nil
	}
	return nil, fmt.Errorf("button: no GPIO chip %q", s.Chip)
}

// Pressed reports whether the button is down (line low).
func (b *Button) Pressed() (bool, error) {
	var d handleData
	if err := ioctl(b.handle.Fd(), ioctlGetValues, unsafe.Pointer(&d)); err != nil {
		return false, err
	}
	return d.Values[0] == 0, nil
}

// Close releases the line.
func (b *Button) Close() { b.handle.Close() }

// WaitHeld polls pressed every tick and returns nil once the button has been
// held down for hold without a break. progress is called on every poll with
// how long it has been held so far (0 only when not pressed), so a caller
// can show feedback or notice a short press. It returns ctx.Err() when ctx ends, or a read error.
func WaitHeld(ctx context.Context, pressed func() (bool, error), hold, tick time.Duration, now func() time.Time, progress func(time.Duration)) error {
	var since time.Time
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		down, err := pressed()
		if err != nil {
			return err
		}
		held := time.Duration(0)
		if down {
			if since.IsZero() {
				since = now()
			}
			held = now().Sub(since)
			if held <= 0 {
				held = time.Nanosecond // down: never reported as 0
			}
		} else {
			since = time.Time{}
		}
		if progress != nil {
			progress(held)
		}
		if down && held >= hold {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
