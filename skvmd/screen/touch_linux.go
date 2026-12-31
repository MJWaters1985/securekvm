// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// touchName is the input device of SecureKVM's axs15205 driver.
const touchName = "SecureKVM front touch"

var inputClass = "/sys/class/input"

// Linux input event codes (include/uapi/linux/input-event-codes.h).
const (
	evSyn, evKey, evAbs = 0, 1, 3
	synReport           = 0
	synDropped          = 3
	absX, absY          = 0, 1
	btnTouch            = 0x14a
)

// openTouch opens the front display's touch input. Only root can read it.
func openTouch() (io.ReadCloser, error) {
	names, _ := filepath.Glob(inputClass + "/event*/device/name")
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err == nil && strings.TrimSpace(string(b)) == touchName {
			f, err := os.Open("/dev/input/" + filepath.Base(filepath.Dir(filepath.Dir(n))))
			if err != nil {
				return nil, err // not f: a nil *os.File in the interface isn't nil
			}
			return f, nil
		}
	}
	return nil, errors.New("no touch input")
}

// eventSize: a timestamp, then type and code (16 bits) and value (32 bits).
const (
	timeSize  = int(unsafe.Sizeof(syscall.Timeval{}))
	eventSize = timeSize + 8
)

// readTouches passes each report from r to report, until reading fails.
func readTouches(r io.Reader, now func() time.Time, report func(panelTouch)) error {
	var (
		buf     = make([]byte, 64*eventSize) // evdev returns whole events
		px, py  int
		down    bool
		wasDown bool
		lost    bool
	)
	for {
		n, err := r.Read(buf)
		if err != nil {
			return err
		}
		if n%eventSize != 0 {
			return io.ErrUnexpectedEOF
		}
		for e := buf[:n]; len(e) > 0; e = e[eventSize:] {
			typ := binary.NativeEndian.Uint16(e[timeSize:])
			code := binary.NativeEndian.Uint16(e[timeSize+2:])
			val := int(int32(binary.NativeEndian.Uint32(e[timeSize+4:])))
			switch {
			case typ == evAbs && code == absX:
				px = val
			case typ == evAbs && code == absY:
				py = val
			case typ == evKey && code == btnTouch:
				down = val != 0
			case typ == evSyn && code == synDropped:
				lost = true
			case typ == evSyn && code == synReport:
				t := panelTouch{down: down, at: now()}
				p := FromPanel(image.Pt(px, py))
				t.x, t.y = p.X, p.Y
				if lost {
					t.lost, t.down, lost, down = true, false, false, false
				}
				if t.lost || t.down || wasDown {
					report(t)
				}
				wasDown = down
			}
		}
	}
}
