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

// findISP returns the V4L2 subdev of the ISP that dev captures from, or ""
// when dev receives the bridge's video directly (RM1PE, RM4PE).
func findISP(dev string) string {
	const class = "/sys/class/video4linux/"
	b, err := os.ReadFile(class + filepath.Base(dev) + "/name")
	if err != nil || strings.TrimSpace(string(b)) != "rkisp_mainpath" {
		return ""
	}
	names, _ := filepath.Glob(class + "v4l-subdev*/name")
	for _, n := range names {
		if b, err := os.ReadFile(n); err == nil && strings.TrimSpace(string(b)) == "rkisp-isp-subdev" {
			return "/dev/" + filepath.Base(filepath.Dir(n))
		}
	}
	return ""
}

// setupISP sets the ISP and the capture device's crop to the input's size.
func setupISP(isp, bridge, dev string, m Mode) error {
	cisp, cbridge, cdev := C.CString(isp), C.CString(bridge), C.CString(dev)
	defer C.free(unsafe.Pointer(cisp))
	defer C.free(unsafe.Pointer(cbridge))
	defer C.free(unsafe.Pointer(cdev))
	var errbuf [256]C.char
	if C.skvm_isp_setup(cisp, cbridge, cdev, C.int(m.Width), C.int(m.Height), &errbuf[0], C.int(len(errbuf))) != 0 {
		return errors.New(C.GoString(&errbuf[0]))
	}
	return nil
}

// InputChanged is returned by Follower.Next when the input mode changed and
// the capture must be opened again.
type InputChanged struct{ From, To Mode }

func (e *InputChanged) Error() string {
	return fmt.Sprintf("input changed from %s to %s", e.From, e.To)
}

// Restart marks the error as a request to reopen the source at once.
func (e *InputChanged) Restart() bool { return true }

// InputReturned is returned by Follower.Next when the input came back in the
// same mode after a loss (e.g. the RM4PE switched computers), or frames
// stopped although the bridge reports a signal: the capture doesn't resume by
// itself and must be opened again.
type InputReturned struct {
	Mode    Mode
	Stalled bool
}

func (e *InputReturned) Error() string {
	if e.Stalled {
		return fmt.Sprintf("no frames from the %s input, reopening the capture", e.Mode)
	}
	return fmt.Sprintf("input back at %s, reopening the capture", e.Mode)
}

// Restart marks the error as a request to reopen the source at once.
func (e *InputReturned) Restart() bool { return true }

// stallRestart is how long frames may stop while the bridge reports a usable
// input before the capture is reopened.
const stallRestart = 3 * time.Second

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
	seen   bool      // the input was usable since the capture was opened
	lost   bool      // the input was lost since the capture was opened
	gone   bool      // the last mode check found no input
	quiet  time.Time // when frames stopped (zero while they arrive)
	signal bool      // the last mode check found a usable input
}

// OpenFollower opens capture at the input's current mode (fallback when the
// mode cannot be read, e.g. no signal yet).
func OpenFollower(dev, subdev string, fallback Mode, baseBitrate int) (*Follower, error) {
	mode, qerr := QueryInput(subdev)
	if qerr != nil {
		if !errors.Is(qerr, ErrNoSignal) {
			return nil, qerr
		}
		mode = fallback
	}
	if isp := findISP(dev); isp != "" {
		if err := setupISP(isp, subdev, dev, mode); err != nil {
			return nil, fmt.Errorf("%s: %w", mode, err)
		}
	}
	enc, err := Open(dev, mode.Width, mode.Height, mode.FPS(), Bitrate(baseBitrate, mode))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", mode, err)
	}
	return &Follower{Encoder: enc, subdev: subdev, mode: mode, seen: qerr == nil, check: time.Now().Add(time.Second)}, nil
}

// Mode is the mode the capture was opened at.
func (f *Follower) Mode() Mode { return f.mode }

// Describe is shown in the viewer's status line.
func (f *Follower) Describe() string { return f.mode.String() }

// Next is Encoder.Next, plus a once-a-second check of the input mode: the
// capture is reopened when the mode changes, when the input comes back after
// a loss, and when frames stop although the input is there.
func (f *Follower) Next(timeout time.Duration, forceIDR bool) ([]byte, bool, bool, error) {
	now := time.Now()
	if now.After(f.check) {
		f.check = now.Add(time.Second)
		m, err := QueryInput(f.subdev)
		f.signal = err == nil
		f.gone = errors.Is(err, ErrNoSignal)
		f.seen = f.seen || f.signal
		switch {
		case errors.Is(err, ErrNoSignal):
			f.lost = true
		case err != nil:
			// interlaced: leave the capture as it is
		case !m.Same(f.mode):
			return nil, false, false, &InputChanged{From: f.mode, To: m}
		case f.lost:
			return nil, false, false, &InputReturned{Mode: m}
		}
	}
	au, key, ok, err := f.Encoder.Next(timeout, forceIDR)
	if err == nil && ok && f.gone && f.seen {
		// What the capture still delivers after the input went away isn't
		// the selected computer's picture.
		return nil, false, false, nil
	}
	if err != nil || ok {
		f.quiet = time.Time{}
		return au, key, ok, err
	}
	if f.quiet.IsZero() {
		f.quiet = now
	} else if f.signal && time.Since(f.quiet) >= stallRestart {
		return nil, false, false, &InputReturned{Mode: f.mode, Stalled: true}
	}
	return au, key, ok, err
}
