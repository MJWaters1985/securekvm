// SPDX-License-Identifier: GPL-2.0-only

// Package slots chooses which of two firmware slots to start, and remembers
// in flash how often each was tried.
//
// It is for devices whose bootloader can't fall back by itself (GL-RMQ1).
// A small start program (cmd/starter) counts an attempt BEFORE it starts a
// slot; the firmware sets the count back once it works. A slot that used up
// its attempts is skipped, so firmware that hangs, crashes or never gets
// going leads to the other slot without anyone at the device.
package slots

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
)

// MaxTries is how often a slot is started without reporting that it works.
const MaxTries = 3

// Slot is what is known about one slot.
type Slot struct {
	Tries int    `json:"tries"` // starts since it last reported that it works
	Note  string `json:"note"`  // why it was last passed over
}

// State is kept in flash.
type State struct {
	Seq       uint32  `json:"seq"`       // the higher one of two copies is the current one
	Preferred int     `json:"preferred"` // 0 = A, 1 = B
	Last      int     `json:"last"`      // the slot started last
	Slot      [2]Slot `json:"slot"`
	// Rotation of the screen (the owner's setting, in degrees), for before
	// the settings are readable.
	Rotation int `json:"rotation,omitempty"`
	// Start is the number of the start program in the flash
	// (keys/start-index); 0: it didn't say.
	Start   int          `json:"start,omitempty"`
	Replace *Replacement `json:"replace,omitempty"` // see replace.go
}

// Name is a slot's letter.
func Name(i int) string { return string(rune('a' + i)) }

// Order returns the slots to try, best first. Slots without attempts left
// are not in it.
func (s *State) Order() []int {
	var o []int
	for _, i := range []int{s.Preferred, 1 - s.Preferred} {
		if s.Slot[i].Tries < MaxTries {
			o = append(o, i)
		}
	}
	return o
}

// Started counts an attempt; it must be in flash before the slot runs.
func (s *State) Started(i int) {
	s.Last = i
	s.Slot[i].Tries++
	s.Slot[i].Note = ""
}

// Works records that the slot started last works. It is used from now on.
func (s *State) Works() {
	s.Slot[s.Last] = Slot{}
	s.Preferred = s.Last
}

// Try makes slot i the next one to start, as after writing an update to it.
func (s *State) Try(i int) {
	s.Slot[i] = Slot{}
	s.Preferred = i
}

const magic = "SKVMSTA1"

// maxState leaves room for longer notes later.
const maxState = 4096

// Encode returns the bytes for flash: magic, length, CRC-32, JSON.
func (s *State) Encode() ([]byte, error) {
	for i := range s.Slot {
		if len(s.Slot[i].Note) > 200 {
			s.Slot[i].Note = s.Slot[i].Note[:200]
		}
	}
	if r := s.Replace; r != nil && len(r.Note) > 200 {
		r.Note = r.Note[:200]
	}
	j, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	b := append([]byte(magic), make([]byte, 8)...)
	binary.LittleEndian.PutUint32(b[8:], uint32(len(j)))
	binary.LittleEndian.PutUint32(b[12:], crc32.ChecksumIEEE(j))
	b = append(b, j...)
	if len(b) > maxState {
		return nil, errors.New("state too long")
	}
	return append(b, make([]byte, maxState-len(b))...), nil
}

// Decode reads what Encode wrote.
func Decode(b []byte) (*State, error) {
	if len(b) < 16 || !bytes.Equal(b[:8], []byte(magic)) {
		return nil, errors.New("no state")
	}
	n := binary.LittleEndian.Uint32(b[8:])
	if n > maxState-16 || int(n) > len(b)-16 {
		return nil, errors.New("state length is wrong")
	}
	j := b[16 : 16+n]
	if crc32.ChecksumIEEE(j) != binary.LittleEndian.Uint32(b[12:]) {
		return nil, errors.New("state checksum is wrong")
	}
	s := new(State)
	if err := json.Unmarshal(j, s); err != nil {
		return nil, err
	}
	if s.Preferred&^1 != 0 || s.Last&^1 != 0 || s.Slot[0].Tries < 0 || s.Slot[1].Tries < 0 {
		return nil, fmt.Errorf("state values are out of range")
	}
	return s, nil
}

// Newest picks the current one of two copies; nil if neither is readable.
func Newest(a, b *State) *State {
	if a == nil || b != nil && int32(b.Seq-a.Seq) > 0 {
		return b
	}
	return a
}
