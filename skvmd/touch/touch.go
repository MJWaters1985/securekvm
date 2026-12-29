// SPDX-License-Identifier: GPL-2.0-only

// Package touch reads the touch screen of the RM4PE (kernel/drivers/misc/
// axs15205.c) or the RMQ1 (the kernel's cst816x driver) from the kernel's
// input device. Only root can open it.
package touch

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var deviceNames = map[string]bool{
	"SecureKVM front touch":               true, // RM4PE
	"Hynitron CST816x Series Touchscreen": true, // RMQ1
}

var inputGlob = "/sys/class/input/event*/device/name"

// ErrNone: the device has no touch screen.
var ErrNone = errors.New("no touch screen")

// Open opens the touch screen's input device.
func Open() (*os.File, error) {
	names, _ := filepath.Glob(inputGlob)
	for _, n := range names {
		if b, err := os.ReadFile(n); err == nil && deviceNames[strings.TrimSpace(string(b))] {
			return os.Open(filepath.Join("/dev/input", filepath.Base(filepath.Dir(filepath.Dir(n)))))
		}
	}
	return nil, ErrNone
}

// Linux input events (include/uapi/linux/input-event-codes.h): the time as
// two machine words (4 bytes each on 32-bit ARM), type, code, value.
const (
	word      = strconv.IntSize / 8
	eventSize = 2*word + 8
	evSyn     = 0x00
	evKey     = 0x01
	evAbs     = 0x03
	absX      = 0x00
	absY      = 0x01
	btnTouch  = 0x14a
)

func readWord(b []byte) uint64 {
	if word == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// settle: a finger that lifts for less than this didn't lift.
const settle = 60 * time.Millisecond

// Kind is what a finger did.
type Kind int

const (
	Down Kind = iota
	Move
	Up
)

// Event is one report about a finger, in the panel's own coordinates.
type Event struct {
	Kind
	At image.Point
	// Again: this Down goes on with the touch before it, which seemed to
	// lift for a moment.
	Again bool
}

// Taps calls tap with the place each time a finger comes down. It returns
// when reading fails.
func Taps(r io.Reader, tap func(image.Point)) error {
	return Events(r, func(e Event) {
		if e.Kind == Down && !e.Again {
			tap(e.At)
		}
	})
}

// Events calls f with everything a finger does. It returns when reading
// fails.
func Events(r io.Reader, f func(Event)) error {
	var (
		buf      [eventSize]byte
		at, last image.Point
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
		now := time.Duration(readWord(buf[0:]))*time.Second + time.Duration(readWord(buf[word:]))*time.Microsecond
		code, value := le.Uint16(buf[2*word+2:]), int32(le.Uint32(buf[2*word+4:]))
		switch le.Uint16(buf[2*word:]) {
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
			switch {
			case down && !touching:
				f(Event{Down, at, ever && now >= lifted && now-lifted < settle})
				last = at
			case down && at != last:
				f(Event{Kind: Move, At: at})
				last = at
			case !down && touching:
				lifted, ever = now, true
				f(Event{Kind: Up, At: last})
			}
			touching = down
		}
	}
}
