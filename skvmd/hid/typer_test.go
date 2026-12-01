// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestTypeTextReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	n := 0
	if err := typeText(context.Background(), d, "aA!\n", 0, func(i int) { n = i }); err != nil {
		t.Fatal(err)
	}
	none := make([]byte, 8)
	want := [][]byte{
		{0, 0, 0x04, 0, 0, 0, 0, 0}, none, // a
		{0x02, 0, 0, 0, 0, 0, 0, 0}, {0x02, 0, 0x04, 0, 0, 0, 0, 0}, none, // A: shift, shift+a
		{0x02, 0, 0, 0, 0, 0, 0, 0}, {0x02, 0, 0x1e, 0, 0, 0, 0, 0}, none, // !
		{0, 0, 0x28, 0, 0, 0, 0, 0}, none, // Enter
	}
	for i, w := range want {
		if got := read(t, kr, 8); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
	if n != 4 {
		t.Fatalf("progress %d, want 4", n)
	}
}

func TestEveryCharacterHasOneStroke(t *testing.T) {
	// Each usage is typed by exactly one plain and at most one shifted character.
	seen := map[stroke]rune{}
	for _, r := range supportedChars() {
		st := usKeys[r]
		if prev, dup := seen[st]; dup {
			t.Fatalf("%q and %q share a key stroke", prev, r)
		}
		seen[st] = r
	}
	if len(seen) != 95+2 { // printable ASCII, tab and newline
		t.Fatalf("%d characters, want 97", len(seen))
	}
}

func TestUnsupportedAndNormalize(t *testing.T) {
	got := Unsupported("héllo€ wörld é\x01")
	want := []string{"é", "€", "ö", "U+0001"}
	if len(got) != len(want) {
		t.Fatalf("got %q want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	if s := NormalizeText("a\r\nb\rc\n"); s != "a\nb\nc\n" {
		t.Fatalf("normalize: %q", s)
	}
}

func TestTyperRejects(t *testing.T) {
	d, _, _ := fakeDevice(t)
	ty := NewTyper(d)
	if _, err := ty.Start("", false, nil); err == nil {
		t.Fatal("accepted empty text")
	}
	if _, err := ty.Start(string(bytes.Repeat([]byte("a"), MaxTypeLen+1)), false, nil); err == nil {
		t.Fatal("accepted text over the limit")
	}
	var ue *UnsupportedError
	if _, err := ty.Start("naïve", false, nil); !errors.As(err, &ue) || ue.Chars[0] != "ï" {
		t.Fatalf("unsupported: %v", err)
	}
}

func TestTyperCancel(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	go func() { // drain reports like a host would
		b := make([]byte, 8)
		for {
			if _, err := kr.Read(b); err != nil {
				return
			}
		}
	}()
	ty := NewTyper(d)
	ended := make(chan TypeStatus, 1)
	if _, err := ty.Start(string(bytes.Repeat([]byte("x"), 500)), true, func(s TypeStatus) { ended <- s }); err != nil {
		t.Fatal(err)
	}
	if _, err := ty.Start("y", false, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("second paste: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	ty.Cancel()
	select {
	case s := <-ended:
		if !s.Cancelled || s.Active || s.Done == 0 || s.Done >= s.Total {
			t.Fatalf("status after cancel: %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typing did not stop")
	}
}

func TestTypeNotReading(t *testing.T) {
	d := &Device{kbd: -1, mouse: -1} // as while suspended for good
	err := typeText(context.Background(), d, "a", 0, func(int) {})
	if !errors.Is(err, errNotReading) {
		t.Fatalf("got %v", err)
	}
}

func TestComboReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	// Ctrl+Alt+Delete
	if err := pressCombo(d, []byte{0xe0, 0xe2, 0x4c}, 0); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		{0x01, 0, 0, 0, 0, 0, 0, 0},
		{0x05, 0, 0, 0, 0, 0, 0, 0},
		{0x05, 0, 0x4c, 0, 0, 0, 0, 0},
		{0x05, 0, 0, 0, 0, 0, 0, 0},
		{0x01, 0, 0, 0, 0, 0, 0, 0},
		make([]byte, 8),
	}
	for i, w := range want {
		if got := read(t, kr, 8); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
}

func TestValidCombo(t *testing.T) {
	bad := [][]byte{
		nil, {0x03}, {0x66}, {0xe8}, {0x04, 0x04},
		{0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a},
	}
	for _, c := range bad {
		if ValidCombo(c) == nil {
			t.Fatalf("accepted % x", c)
		}
	}
	for _, c := range [][]byte{{0xe3}, {0xe2, 0x2b}, {0xe0, 0xe2, 0x4c}, {0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0xe1}} {
		if err := ValidCombo(c); err != nil {
			t.Fatalf("% x: %v", c, err)
		}
	}
}
