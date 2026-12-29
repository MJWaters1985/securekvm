// SPDX-License-Identifier: GPL-2.0-only

package slots

import (
	"slices"
	"testing"
)

func TestFallback(t *testing.T) {
	s := new(State)
	var ran []int
	for range 10 { // no slot ever reports that it works
		o := s.Order()
		if len(o) == 0 {
			break
		}
		s.Started(o[0])
		ran = append(ran, o[0])
	}
	if !slices.Equal(ran, []int{0, 0, 0, 1, 1, 1}) {
		t.Fatal(ran)
	}
}

func TestWorks(t *testing.T) {
	s := new(State)
	for range 3 {
		s.Started(s.Order()[0])
	}
	s.Started(s.Order()[0])
	s.Works() // B works: it is used from now on, and A stays out
	if s.Preferred != 1 || !slices.Equal(s.Order(), []int{1}) || s.Slot[1].Tries != 0 {
		t.Fatalf("%+v", s)
	}
	s.Try(0) // an update was written to A
	if !slices.Equal(s.Order(), []int{0, 1}) {
		t.Fatalf("%+v", s)
	}
	for range MaxTries {
		s.Started(s.Order()[0])
	}
	if !slices.Equal(s.Order(), []int{1}) { // the update is bad: back to B
		t.Fatalf("%+v", s)
	}
}

func TestEncode(t *testing.T) {
	s := &State{Seq: 7, Preferred: 1, Last: 1, Slot: [2]Slot{{Tries: 3, Note: "x"}, {}}}
	b, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil || *got != *s {
		t.Fatal(got, err)
	}
	for i := 0; i < 80; i++ {
		c := slices.Clone(b)
		c[i] ^= 0x10
		if _, err := Decode(c); err == nil {
			t.Fatal("damage accepted at", i)
		}
	}
	for _, b := range [][]byte{nil, make([]byte, maxState), slices.Repeat([]byte{0xff}, maxState), b[:20]} {
		if _, err := Decode(b); err == nil {
			t.Fatal("accepted")
		}
	}
}

func TestNewest(t *testing.T) {
	a, b := &State{Seq: 0xffffffff}, &State{Seq: 0}
	if Newest(a, b) != b || Newest(b, a) != b || Newest(nil, a) != a || Newest(a, nil) != a || Newest(nil, nil) != nil {
		t.Fatal()
	}
}
