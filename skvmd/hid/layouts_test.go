// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"context"
	"testing"
)

// The keys on which a layout differs, written out from the physical
// keyboard: modifier byte and usage.
func TestLayoutKeys(t *testing.T) {
	for id, want := range map[string]map[rune]stroke{
		"us": {
			'@': {0x02, 0x1f}, '#': {0x02, 0x20}, '"': {0x02, 0x34}, '\'': {0, 0x34},
			'\\': {0, 0x31}, '|': {0x02, 0x31}, '`': {0, 0x35}, '~': {0x02, 0x35},
		},
		"uk": {
			'"': {0x02, 0x1f}, '£': {0x02, 0x20}, '@': {0x02, 0x34}, '\'': {0, 0x34},
			'#': {0, 0x32}, '~': {0x02, 0x32}, '\\': {0, 0x64}, '|': {0x02, 0x64},
			'`': {0, 0x35}, '¬': {0x02, 0x35}, '€': {0x40, 0x21},
			'!': {0x02, 0x1e}, '$': {0x02, 0x21}, '%': {0x02, 0x22}, '^': {0x02, 0x23},
			'&': {0x02, 0x24}, '*': {0x02, 0x25}, '(': {0x02, 0x26}, ')': {0x02, 0x27},
		},
	} {
		l := mustLayout(t, id)
		for r, st := range want {
			if l.keys[r] != st {
				t.Errorf("%s %q: %+v, want %+v", id, r, l.keys[r], st)
			}
		}
	}
}

// Every usage must be in the range the keyboard descriptor declares.
func TestLayoutUsagesInDescriptor(t *testing.T) {
	for _, l := range layouts {
		for r, st := range l.keys {
			if st.usage < 0x04 || st.usage > 0x65 {
				t.Errorf("%s %q: usage %#x", l.id, r, st.usage)
			}
		}
	}
}

func TestTypeAltGr(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	if err := typeText(context.Background(), d, mustLayout(t, "uk"), "€", 0, func(int) {}); err != nil {
		t.Fatal(err)
	}
	for i, w := range [][]byte{
		{0x40, 0, 0, 0, 0, 0, 0, 0}, {0x40, 0, 0x21, 0, 0, 0, 0, 0}, make([]byte, 8),
	} {
		if got := read(t, kr, 8); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
}

func TestLayoutLookup(t *testing.T) {
	if l, ok := findLayout(""); !ok || l.id != DefaultLayout {
		t.Fatalf("default layout: %q %v", l.id, ok)
	}
	if ValidLayout("") || ValidLayout("xx") || !ValidLayout("uk") {
		t.Fatal("ValidLayout")
	}
	if ls := Layouts(); len(ls) != 2 || ls[0].ID != "us" || len([]rune(ls[1].Chars)) != 100 {
		t.Fatalf("Layouts: %+v", ls)
	}
}

func TestKeyLabels(t *testing.T) {
	want := map[string]map[int][3]string{
		"us": {0x04: {"a", "A"}, 0x1f: {"2", "@"}, 0x20: {"3", "#"}, 0x31: {"\\", "|"}, 0x34: {"'", "\""}, 0x35: {"`", "~"}},
		"uk": {0x04: {"a", "A"}, 0x1f: {"2", "\""}, 0x20: {"3", "£"}, 0x21: {"4", "$", "€"}, 0x32: {"#", "~"},
			0x34: {"'", "@"}, 0x35: {"`", "¬"}, 0x64: {"\\", "|"}},
	}
	for _, l := range Layouts() {
		for usage, k := range want[l.ID] {
			if l.Keys[usage] != k {
				t.Errorf("%s key 0x%02x: %q, want %q", l.ID, usage, l.Keys[usage], k)
			}
		}
		n := 0
		for _, k := range l.Keys {
			for _, c := range k {
				if c != "" {
					n++
				}
			}
		}
		if want := len([]rune(l.Chars)) - 3; n != want { // all but Space, Enter and Tab
			t.Errorf("%s: %d labels, want %d", l.ID, n, want)
		}
	}
}
