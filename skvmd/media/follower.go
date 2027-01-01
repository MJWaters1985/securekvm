// SPDX-License-Identifier: GPL-2.0-only

package media

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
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

const (
	// stallRestart is how long frames may stop while the bridge reports a
	// usable input before the capture is reopened.
	stallRestart = 3 * time.Second
	// The input mode is read once a second while frames arrive, and more
	// often when they stop: a switch to another computer is then noticed at
	// once, and so is the new computer's signal.
	modeCheck  = time.Second
	quietCheck = 100 * time.Millisecond
)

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
	enc    *Encoder // nil once the input went away
	subdev string
	mode   Mode
	check  time.Time // when to read the mode next
	seen   bool      // the input was usable since the capture was opened
	lost   bool      // the input was lost since the capture was opened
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
	enc, err := Open(dev, mode.Width, mode.Height, mode.FPS(), Bitrate(baseBitrate, mode))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", mode, err)
	}
	return &Follower{enc: enc, subdev: subdev, mode: mode, seen: qerr == nil, check: time.Now().Add(modeCheck)}, nil
}

// Mode is the mode the capture was opened at.
func (f *Follower) Mode() Mode { return f.mode }

// Describe is shown in the viewer's status line.
func (f *Follower) Describe() string { return f.mode.String() }

// Direct is Encoder.Direct, right after opening.
func (f *Follower) Direct() bool { return f.enc != nil && f.enc.Direct() }

// Close stops the capture.
func (f *Follower) Close() {
	if f.enc != nil {
		f.enc.Close()
		f.enc = nil
	}
}

// checkMode reads the input mode. The error asks for a restart when the mode
// changed or the input came back; gone is true when the input just went away.
func (f *Follower) checkMode() (gone bool, err error) {
	m, qerr := QueryInput(f.subdev)
	f.signal = qerr == nil
	f.seen = f.seen || f.signal
	f.check = time.Now().Add(modeCheck)
	switch {
	case errors.Is(qerr, ErrNoSignal):
		f.check = time.Now().Add(quietCheck)
		gone = !f.lost
		f.lost = true
		if f.seen {
			// What the capture still delivers isn't the selected
			// computer's picture. Stopping it takes half a second, which
			// is better spent now than when the input is back.
			f.Close()
		}
	case qerr != nil:
		// interlaced: leave the capture as it is
	case !m.Same(f.mode):
		return false, &InputChanged{From: f.mode, To: m}
	case f.lost:
		return false, &InputReturned{Mode: m}
	}
	return gone, nil
}

// Next is Encoder.Next, plus a check of the input mode: the capture is
// reopened when the mode changes, when the input comes back after a loss,
// and when frames stop although the input is there. ok is false at once when
// the input goes away.
func (f *Follower) Next(timeout time.Duration, forceIDR bool) ([]byte, bool, bool, error) {
	end := time.Now().Add(timeout)
	for {
		if !time.Now().Before(f.check) {
			if gone, err := f.checkMode(); err != nil || gone {
				return nil, false, false, err
			}
		}
		left := time.Until(end)
		if left <= 0 {
			return nil, false, false, nil
		}
		if f.enc == nil {
			time.Sleep(min(left, quietCheck))
			continue
		}
		au, key, ok, err := f.enc.Next(min(left, quietCheck), forceIDR)
		if err != nil || ok {
			f.quiet = time.Time{}
			return au, key, ok, err
		}
		now := time.Now()
		if f.quiet.IsZero() {
			f.quiet = now
		} else if f.signal && now.Sub(f.quiet) >= stallRestart {
			return nil, false, false, &InputReturned{Mode: f.mode, Stalled: true}
		}
		if next := now.Add(quietCheck); next.Before(f.check) {
			f.check = next
		}
	}
}
