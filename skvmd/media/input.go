// SPDX-License-Identifier: GPL-2.0-only

package media

/*
#include <stdlib.h>
#include "media.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"
)

// Mode is an HDMI input mode.
type Mode struct {
	Width, Height int
	MilliHz       int // frame rate in 1/1000 Hz (59940 = 59.94 Hz)
}

// FPS is the frame rate rounded to whole frames (at least 1).
func (m Mode) FPS() int {
	f := (m.MilliHz + 500) / 1000
	if f < 1 {
		f = 1
	}
	return f
}

func (m Mode) String() string {
	hz := fmt.Sprintf("%d Hz", m.FPS())
	if d := m.MilliHz % 1000; d != 0 && d > 20 && d < 980 {
		hz = fmt.Sprintf("%.2f Hz", float64(m.MilliHz)/1000)
	}
	return fmt.Sprintf("%d×%d at %s", m.Width, m.Height, hz)
}

// Same reports whether two modes need the same capture setup (frame rates
// within 0.5 Hz count as equal: drivers measure them slightly differently).
func (m Mode) Same(o Mode) bool {
	d := m.MilliHz - o.MilliHz
	return m.Width == o.Width && m.Height == o.Height && d > -500 && d < 500
}

// ErrNoSignal is returned by QueryInput when there is no usable input.
var ErrNoSignal = errors.New("no usable HDMI signal")

// QueryInput reads the current input mode from the HDMI bridge subdev.
func QueryInput(subdev string) (Mode, error) {
	cdev := C.CString(subdev)
	defer C.free(unsafe.Pointer(cdev))
	var w, h, mhz, il C.int
	var errbuf [256]C.char
	if C.skvm_query_input(cdev, &w, &h, &mhz, &il, &errbuf[0], C.int(len(errbuf))) != 0 {
		return Mode{}, fmt.Errorf("%w: %s", ErrNoSignal, C.GoString(&errbuf[0]))
	}
	m := Mode{Width: int(w), Height: int(h), MilliHz: int(mhz)}
	if il != 0 {
		return m, fmt.Errorf("%s interlaced input is not supported", m)
	}
	return m, nil
}

// bridgeNames are the HDMI-to-CSI bridges skvmd follows: the RM1PE's
// LT6911C and the RM4PE's GSV1127x.
var bridgeNames = []string{"lt6911", "gsv1127x"}

// FindBridge returns the V4L2 subdev of the HDMI-to-CSI bridge, if any.
func FindBridge() string {
	names, _ := filepath.Glob("/sys/class/video4linux/v4l-subdev*/name")
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			continue
		}
		name := strings.ToLower(string(b))
		for _, want := range bridgeNames {
			if strings.Contains(name, want) {
				return "/dev/" + filepath.Base(filepath.Dir(n))
			}
		}
	}
	return ""
}

// InputChanged is returned by Follower.Next when the input mode changed and
// the capture must be opened again.
type InputChanged struct{ From, To Mode }

func (e *InputChanged) Error() string {
	return fmt.Sprintf("input changed from %s to %s", e.From, e.To)
}

// Restart marks the error as a request to reopen the source at once.
func (e *InputChanged) Restart() bool { return true }

// Bitrate scales base (the rate for 1080p60) to the mode's pixel rate,
// between a quarter and twice base.
func Bitrate(base int, m Mode) int {
	ref := 1920.0 * 1080 * 60
	b := float64(base) * float64(m.Width) * float64(m.Height) * float64(m.FPS()) / ref
	return int(min(max(b, float64(base)/4), float64(base)*2))
}

// Follower captures at the bridge's current input mode and reports when the
// mode changes, so the caller can reopen it at the new size.
type Follower struct {
	*Encoder
	subdev string
	mode   Mode
	check  time.Time
}

// OpenFollower opens capture at the input's current mode (fallback when the
// mode cannot be read, e.g. no signal yet).
func OpenFollower(dev, subdev string, fallback Mode, baseBitrate int) (*Follower, error) {
	mode, err := QueryInput(subdev)
	if err != nil {
		if !errors.Is(err, ErrNoSignal) {
			return nil, err
		}
		mode = fallback
	}
	enc, err := Open(dev, mode.Width, mode.Height, mode.FPS(), Bitrate(baseBitrate, mode))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", mode, err)
	}
	return &Follower{Encoder: enc, subdev: subdev, mode: mode, check: time.Now().Add(time.Second)}, nil
}

// Mode is the mode the capture was opened at.
func (f *Follower) Mode() Mode { return f.mode }

// Describe is shown in the viewer's status line.
func (f *Follower) Describe() string { return f.mode.String() }

// Next is Encoder.Next, plus a once-a-second check of the input mode.
func (f *Follower) Next(timeout time.Duration, forceIDR bool) ([]byte, bool, bool, error) {
	if now := time.Now(); now.After(f.check) {
		f.check = now.Add(time.Second)
		if m, err := QueryInput(f.subdev); err == nil && !m.Same(f.mode) {
			return nil, false, false, &InputChanged{From: f.mode, To: m}
		}
	}
	return f.Encoder.Next(timeout, forceIDR)
}
