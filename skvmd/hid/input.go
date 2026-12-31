// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"encoding/binary"
	"errors"
)

// Input messages from the browser (WebRTC data channel "hid", binary):
//
//	0x01 down usage                      key press (down=1) / release (down=0)
//	0x02 buttons xLE16 yLE16 wheel(int8) pointer
//	0x03                                 release all keys and buttons
//	0x04 buttons dxLE16 dyLE16 wheel(int8) relative mouse, signed movement
const (
	msgKey        = 0x01
	msgPointer    = 0x02
	msgReleaseAll = 0x03
	msgRelative   = 0x04
)

// Sink receives decoded input. *Device implements it.
type Sink interface {
	Key(usage byte, down bool) error
	Pointer(buttons byte, x, y uint16, wheel int8) error
	Relative(buttons byte, dx, dy int16, wheel int8) error
	ReleaseAll()
}

var errBadMessage = errors.New("malformed input message")

// Dispatch validates one message and applies it to s. Anything malformed is
// rejected without side effects.
func Dispatch(s Sink, m []byte) error {
	if len(m) == 0 {
		return errBadMessage
	}
	switch m[0] {
	case msgKey:
		if len(m) != 3 || m[1] > 1 {
			return errBadMessage
		}
		u := m[2]
		if !(u >= 0x04 && u <= 0x65) && !(u >= 0xe0 && u <= 0xe7) {
			return errBadMessage
		}
		return s.Key(u, m[1] == 1)
	case msgPointer:
		if len(m) != 7 {
			return errBadMessage
		}
		x := binary.LittleEndian.Uint16(m[2:4])
		y := binary.LittleEndian.Uint16(m[4:6])
		if x > MaxAbs || y > MaxAbs || m[1] > 0x1f {
			return errBadMessage
		}
		return s.Pointer(m[1], x, y, int8(m[6]))
	case msgRelative:
		if len(m) != 7 || m[1] > 0x1f {
			return errBadMessage
		}
		dx := int16(binary.LittleEndian.Uint16(m[2:4]))
		dy := int16(binary.LittleEndian.Uint16(m[4:6]))
		return s.Relative(m[1], dx, dy, int8(m[6]))
	case msgReleaseAll:
		if len(m) != 1 {
			return errBadMessage
		}
		s.ReleaseAll()
		return nil
	}
	return errBadMessage
}
