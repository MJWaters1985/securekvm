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

func putWord(b []byte, v uint64) {
	if word == 4 {
		binary.LittleEndian.PutUint32(b, uint32(v))
	} else {
		binary.LittleEndian.PutUint64(b, v)
	}
}

func (s *stream) ev(ms int, typ, code uint16, value int32) {
	b := make([]byte, eventSize)
	putWord(b, uint64(ms/1000))
	putWord(b[word:], uint64(ms%1000*1000))
	binary.LittleEndian.PutUint16(b[2*word:], typ)
	binary.LittleEndian.PutUint16(b[2*word+2:], code)
	binary.LittleEndian.PutUint32(b[2*word+4:], uint32(value))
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

func TestEvents(t *testing.T) {
	var s stream
	at := func(ms, x int, down int32) {
		s.ev(ms, evAbs, absX, int32(x))
		s.ev(ms, evKey, btnTouch, down)
		s.ev(ms, evSyn, 0, 0)
	}
	at(1000, 100, 1)
	at(1010, 100, 1) // nothing new
	at(1020, 90, 1)
	at(1030, 0, 0) // where it lifts is not reported reliably
	at(1050, 80, 1)
	at(1100, 80, 0)
	at(1200, 70, 1)
	var got []Event
	if err := Events(&s, func(e Event) { got = append(got, e) }); !errors.Is(err, io.EOF) {
		t.Error(err)
	}
	p := func(x int) image.Point { return image.Pt(x, 0) }
	want := []Event{{Down, p(100), false}, {Move, p(90), false}, {Up, p(90), false},
		{Down, p(80), true}, {Up, p(80), false}, {Down, p(70), false}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
