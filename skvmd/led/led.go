// SPDX-License-Identifier: GPL-2.0-only

// Package led drives the front status LED.
//
// On the RM1PE it is a two-colour LED with a white and a blue die, each
// lit while its GPIO line is low (GPIO5 pin 26: blue, pin 27: white):
//
//	pin 26  pin 27  LED
//	high    low     white
//	low     high    blue
//	high    high    off
//	low     low     light blue (both dies)
//
// The boot loader leaves it blue; skvmd turns it white once it is serving,
// or off.
//
// The lines are held through the GPIO character device (v1 line-handle
// API) for as long as the process runs.
package led

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Colour is a state the LED can show.
type Colour int

const (
	Off Colour = iota
	White
	Blue
)

func (c Colour) String() string {
	switch c {
	case White:
		return "white"
	case Blue:
		return "blue"
	}
	return "off"
}

// Linux GPIO uAPI v1 (include/uapi/linux/gpio.h).
const (
	gpioMaxLines   = 64
	handleOutput   = 1 << 1
	ioctlChipInfo  = 0x8044b401 // GPIO_GET_CHIPINFO_IOCTL
	ioctlLineReq   = 0xc16cb403 // GPIO_GET_LINEHANDLE_IOCTL
	ioctlSetValues = 0xc040b409 // GPIOHANDLE_SET_LINE_VALUES_IOCTL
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

// Spec names the LED lines: "<chip label>:<line A>,<line B>", e.g.
// "gpio5:26,27": line A lights blue when low, line B lights white when low.
type Spec struct {
	Chip string
	A, B uint32
}

// ParseSpec parses "gpio5:26,27".
func ParseSpec(s string) (Spec, error) {
	chip, lines, ok := strings.Cut(s, ":")
	a, b, ok2 := strings.Cut(lines, ",")
	if !ok || !ok2 || chip == "" {
		return Spec{}, fmt.Errorf("led: %q: want chip:lineA,lineB", s)
	}
	la, err1 := strconv.ParseUint(a, 10, 32)
	lb, err2 := strconv.ParseUint(b, 10, 32)
	if err1 != nil || err2 != nil || la == lb {
		return Spec{}, fmt.Errorf("led: %q: bad line numbers", s)
	}
	return Spec{Chip: chip, A: uint32(la), B: uint32(lb)}, nil
}

// LED is safe for concurrent use.
type LED struct {
	mu     sync.Mutex
	handle *os.File
	colour Colour
}

func findChip(label string) (*os.File, error) {
	paths, _ := filepath.Glob("/dev/gpiochip*")
	for _, p := range paths {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		var ci chipInfo
		if ioctl(f.Fd(), ioctlChipInfo, unsafe.Pointer(&ci)) == nil &&
			string(bytes.TrimRight(ci.Label[:], "\x00")) == label {
			return f, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("led: no GPIO chip %q", label)
}

// Open claims the two lines as outputs, leaving the LED as it was set at
// request time to initial.
func Open(s Spec, initial Colour) (*LED, error) {
	chip, err := findChip(s.Chip)
	if err != nil {
		return nil, err
	}
	defer chip.Close()
	var rq handleRequest
	rq.LineOffsets[0], rq.LineOffsets[1] = s.A, s.B
	rq.Lines = 2
	rq.Flags = handleOutput
	rq.DefaultValues[0], rq.DefaultValues[1] = levels(initial)
	copy(rq.ConsumerLabel[:], "skvmd-led")
	if err := ioctl(chip.Fd(), ioctlLineReq, unsafe.Pointer(&rq)); err != nil {
		return nil, fmt.Errorf("led: request lines %d,%d: %w", s.A, s.B, err)
	}
	if rq.Fd <= 0 {
		return nil, errors.New("led: no line handle")
	}
	return &LED{handle: os.NewFile(uintptr(rq.Fd), "led"), colour: initial}, nil
}

// levels gives the line values (A, B) for c; each die is lit by a low line.
func levels(c Colour) (a, b uint8) {
	switch c {
	case White:
		return 1, 0 // blue die off, white die on
	case Blue:
		return 0, 1
	}
	return 1, 1 // both dies off
}

// Set shows c.
func (l *LED) Set(c Colour) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var d handleData
	d.Values[0], d.Values[1] = levels(c)
	if err := ioctl(l.handle.Fd(), ioctlSetValues, unsafe.Pointer(&d)); err != nil {
		return fmt.Errorf("led: %w", err)
	}
	l.colour = c
	return nil
}

// Colour is what the LED currently shows.
func (l *LED) Colour() Colour {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.colour
}

// Close releases the lines (the LED keeps its last state).
func (l *LED) Close() { l.handle.Close() }
