// SPDX-License-Identifier: GPL-2.0-only

// Package touch reads the RM4PE's front touch screen from the kernel's
// input device (kernel/drivers/misc/axs15205.c). Only root can open it.
package touch

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const deviceName = "SecureKVM front touch"

var inputGlob = "/sys/class/input/event*/device/name"

// ErrNone: the device has no touch screen.
var ErrNone = errors.New("no touch screen")

// Open opens the touch screen's input device.
func Open() (*os.File, error) {
	names, _ := filepath.Glob(inputGlob)
	for _, n := range names {
		if b, err := os.ReadFile(n); err == nil && strings.TrimSpace(string(b)) == deviceName {
			return os.Open(filepath.Join("/dev/input", filepath.Base(filepath.Dir(filepath.Dir(n)))))
		}
	}
	return nil, ErrNone
}

// Linux input events (include/uapi/linux/input-event-codes.h), as 64-bit
// kernels write them: a 16-byte time, type, code, value.
const (
	eventSize = 24
	evSyn     = 0x00
	evKey     = 0x01
	evAbs     = 0x03
	absX      = 0x00
	absY      = 0x01
	btnTouch  = 0x14a
)

// settle: a finger that lifts for less than this didn't lift.
const settle = 60 * time.Millisecond

// Taps calls tap with the place, in the panel's own coordinates, each time a
// finger comes down. It returns when reading fails.
func Taps(r io.Reader, tap func(image.Point)) error {
	var (
		buf      [eventSize]byte
		at       image.Point
		down     bool // as of the last event
		touching bool // as of the last report
		lifted   time.Duration
		ever     bool
	)
	for {
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return err
		}
		le := binary.LittleEndian
		now := time.Duration(le.Uint64(buf[0:]))*time.Second + time.Duration(le.Uint64(buf[8:]))*time.Microsecond
		code, value := le.Uint16(buf[18:]), int32(le.Uint32(buf[20:]))
		switch le.Uint16(buf[16:]) {
		case evAbs:
			switch code {
			case absX:
				at.X = int(value)
			case absY:
				at.Y = int(value)
			}
		case evKey:
			if code == btnTouch {
				down = value != 0
			}
		case evSyn:
			if down && !touching && (!ever || now < lifted || now-lifted >= settle) {
				tap(at)
			}
			if !down && touching {
				lifted, ever = now, true
			}
			touching = down
		}
	}
}
