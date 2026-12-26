// SPDX-License-Identifier: GPL-2.0-only

package touch

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"slices"
	"testing"
)

type stream struct{ bytes.Buffer }

func (s *stream) ev(ms int, typ, code uint16, value int32) {
	b := make([]byte, eventSize)
	binary.LittleEndian.PutUint64(b, uint64(ms/1000))
	binary.LittleEndian.PutUint64(b[8:], uint64(ms%1000*1000))
	binary.LittleEndian.PutUint16(b[16:], typ)
	binary.LittleEndian.PutUint16(b[18:], code)
	binary.LittleEndian.PutUint32(b[20:], uint32(value))
	s.Write(b)
}

func TestTaps(t *testing.T) {
	var s stream
	// Down at 10,20; moves; lifts.
	s.ev(1000, evAbs, absX, 10)
	s.ev(1000, evAbs, absY, 20)
	s.ev(1000, evKey, btnTouch, 1)
	s.ev(1000, evSyn, 0, 0)
	s.ev(1020, evAbs, absX, 12)
	s.ev(1020, evSyn, 0, 0)
	s.ev(1100, evKey, btnTouch, 0)
	s.ev(1100, evSyn, 0, 0)
	// A flicker is still the same touch.
	s.ev(1120, evKey, btnTouch, 1)
	s.ev(1120, evSyn, 0, 0)
	s.ev(1200, evKey, btnTouch, 0)
	s.ev(1200, evSyn, 0, 0)
	// The kernel leaves out what didn't change: X is still 12.
	s.ev(1400, evAbs, absY, 600)
	s.ev(1400, evKey, btnTouch, 1)
	s.ev(1400, evSyn, 0, 0)
	var got []image.Point
	if err := Taps(&s, func(p image.Point) { got = append(got, p) }); !errors.Is(err, io.EOF) {
		t.Error(err)
	}
	if want := []image.Point{{X: 10, Y: 20}, {X: 12, Y: 600}}; !slices.Equal(got, want) {
		t.Errorf("taps %v, want %v", got, want)
	}
}
