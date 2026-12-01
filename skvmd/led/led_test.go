// SPDX-License-Identifier: GPL-2.0-only

package led

import (
	"testing"
	"unsafe"
)

// The ioctl numbers encode the struct sizes; they must match the kernel's.
func TestUAPISizes(t *testing.T) {
	for name, c := range map[string]struct{ got, want uintptr }{
		"gpiochip_info":       {unsafe.Sizeof(chipInfo{}), 68},
		"gpiohandle_request":  {unsafe.Sizeof(handleRequest{}), 364},
		"gpiohandle_data":     {unsafe.Sizeof(handleData{}), 64},
		"chipinfo ioctl size": {(ioctlChipInfo >> 16) & 0x3fff, 68},
		"linereq ioctl size":  {(ioctlLineReq >> 16) & 0x3fff, 364},
		"setvals ioctl size":  {(ioctlSetValues >> 16) & 0x3fff, 64},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", name, c.got, c.want)
		}
	}
}

func TestParseSpec(t *testing.T) {
	s, err := ParseSpec("gpio5:26,27")
	if err != nil || s != (Spec{Chip: "gpio5", A: 26, B: 27}) {
		t.Fatalf("got %+v, %v", s, err)
	}
	for _, bad := range []string{"", "gpio5", "gpio5:26", ":26,27", "gpio5:26,26", "gpio5:a,b"} {
		if _, err := ParseSpec(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestLevels(t *testing.T) {
	for c, want := range map[Colour][2]uint8{White: {1, 0}, Blue: {0, 1}, Off: {1, 1}} {
		a, b := levels(c)
		if [2]uint8{a, b} != want {
			t.Errorf("%v: %d,%d", c, a, b)
		}
	}
}
