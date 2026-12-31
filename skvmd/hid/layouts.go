// SPDX-License-Identifier: GPL-2.0-only

package hid

import "sort"

// Keyboard layouts for typed text. A layout says which key produces each
// character on the managed computer, so it has to be the one set there.
// Live typing doesn't use these: the viewer sends key positions.

// DefaultLayout is used when none is chosen.
const DefaultLayout = "us"

const modAltGr = 0x40 // right Alt in the report's modifier byte

type layout struct {
	id, name string
	keys     map[rune]stroke
}

// Layout describes a layout for the viewer.
type Layout struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Chars string `json:"chars"` // every character it can type
	// Keys has what each key types, for the labels of the on-screen
	// keyboard: plain, with Shift and with AltGr ("" for nothing).
	Keys map[int][3]string `json:"keys"`
}

type keyPair struct {
	plain, shifted rune
	usage          byte
}

// baseKeys are the keys the US and UK layouts share.
func baseKeys() map[rune]stroke {
	m := map[rune]stroke{
		' ': {0, 0x2c}, '\n': {0, 0x28}, '\t': {0, 0x2b},
	}
	for i := 0; i < 26; i++ {
		m['a'+rune(i)] = stroke{0, 0x04 + byte(i)}
		m['A'+rune(i)] = stroke{modShift, 0x04 + byte(i)}
	}
	for i, c := range "1234567890" {
		m[c] = stroke{0, 0x1e + byte(i)}
	}
	addPairs(m, []keyPair{
		{'-', '_', 0x2d}, {'=', '+', 0x2e}, {'[', '{', 0x2f}, {']', '}', 0x30},
		{';', ':', 0x33}, {',', '<', 0x36}, {'.', '>', 0x37}, {'/', '?', 0x38},
	})
	return m
}

func addPairs(m map[rune]stroke, pairs []keyPair) {
	for _, k := range pairs {
		m[k.plain] = stroke{0, k.usage}
		m[k.shifted] = stroke{modShift, k.usage}
	}
}

func addShiftedDigits(m map[rune]stroke, digits string) {
	i := byte(0)
	for _, c := range digits {
		m[c] = stroke{modShift, 0x1e + i}
		i++
	}
}

// usKeys maps the characters a US layout types to key strokes.
var usKeys = func() map[rune]stroke {
	m := baseKeys()
	addShiftedDigits(m, "!@#$%^&*()")
	addPairs(m, []keyPair{{'\\', '|', 0x31}, {'\'', '"', 0x34}, {'`', '~', 0x35}})
	return m
}()

// ukKeys is the UK layout of Windows and Linux: 0x32 is the key next to
// Enter and 0x64 the one next to the left Shift.
var ukKeys = func() map[rune]stroke {
	m := baseKeys()
	addShiftedDigits(m, "!\"£$%^&*()")
	addPairs(m, []keyPair{{'#', '~', 0x32}, {'\'', '@', 0x34}, {'`', '¬', 0x35}, {'\\', '|', 0x64}})
	m['€'] = stroke{modAltGr, 0x21} // AltGr+4
	return m
}()

var layouts = []layout{
	{"us", "US English", usKeys},
	{"uk", "UK English", ukKeys},
}

func findLayout(id string) (layout, bool) {
	if id == "" {
		id = DefaultLayout
	}
	for _, l := range layouts {
		if l.id == id {
			return l, true
		}
	}
	return layout{}, false
}

// ValidLayout reports whether id names a layout.
func ValidLayout(id string) bool {
	_, ok := findLayout(id)
	return ok && id != ""
}

// Layouts lists the layouts for the viewer.
func Layouts() []Layout {
	out := make([]Layout, 0, len(layouts))
	for _, l := range layouts {
		out = append(out, Layout{ID: l.id, Name: l.name, Chars: string(l.chars()), Keys: l.labels()})
	}
	return out
}

func (l layout) labels() map[int][3]string {
	out := map[int][3]string{}
	for r, st := range l.keys {
		if r <= ' ' {
			continue // Space, Enter and Tab have names, not characters
		}
		k := out[int(st.usage)]
		switch st.mods {
		case 0:
			k[0] = string(r)
		case modShift:
			k[1] = string(r)
		case modAltGr:
			k[2] = string(r)
		}
		out[int(st.usage)] = k
	}
	return out
}

func (l layout) chars() []rune {
	out := make([]rune, 0, len(l.keys))
	for r := range l.keys {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
