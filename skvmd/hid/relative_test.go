// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"os"
	"syscall"
	"testing"
	"time"
)

func relativeDevice(t *testing.T) (*Device, *os.File) {
	t.Helper()
	d, _, _ := fakeDevice(t)
	var p [2]int
	if err := syscall.Pipe(p[:]); err != nil {
		t.Fatal(err)
	}
	r := os.NewFile(uintptr(p[0]), "r")
	t.Cleanup(func() { r.Close() })
	d.rel = p[1]
	return d, r
}

func TestRelativeMovement(t *testing.T) {
	d, r := relativeDevice(t)
	// 300 right, 10 up, button 1, one step down: three reports, one with the wheel.
	if err := Dispatch(d, []byte{0x04, 0x01, 0x2c, 0x01, 0xf6, 0xff, 0xff}); err != nil {
		t.Fatal(err)
	}
	x, y, wheel := 0, 0, 0
	for i := 0; i < 3; i++ {
		b := read(t, r, 4)
		if b[0] != 1 {
			t.Fatalf("report %d: % x", i, b)
		}
		x, y, wheel = x+int(int8(b[1])), y+int(int8(b[2])), wheel+int(int8(b[3]))
	}
	if x != 300 || y != -10 || wheel != -1 {
		t.Fatalf("moved %d, %d, wheel %d", x, y, wheel)
	}
	// Any movement is split into steps that fit and add up.
	for _, v := range []int16{0, 1, -1, 127, -127, 128, -128, 255, 1000, -1000} {
		if err := d.Relative(0, v, -v, 0); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4096)
		n, err := r.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		x, y = 0, 0
		for i := 0; i < n; i += 4 {
			if buf[i+1] == 0x80 || buf[i+2] == 0x80 {
				t.Fatalf("%d: -128 is outside the descriptor's range", v)
			}
			x, y = x+int(int8(buf[i+1])), y+int(int8(buf[i+2]))
		}
		if x != int(v) || y != -int(v) {
			t.Fatalf("%d: moved %d, %d in %d reports", v, x, y, n/4)
		}
	}
	// The extremes are limited, not wrapped.
	if err := d.Relative(0, -32768, 32767, 0); err != nil {
		t.Fatal(err)
	}
	if b := read(t, r, 4*relReports); int8(b[1]) != -127 || int8(b[2]) != 127 {
		t.Fatalf("% x", b)
	}
}

func TestRelativeWithoutTheMouse(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	if err := d.Relative(1, 5, 5, 0); err != nil {
		t.Fatal(err)
	}
	if d.relButtons != 0 {
		t.Fatal("a button counts as held")
	}
	d.ReleaseAll()
	read(t, kr, 8)
	read(t, mr, 6)
}

// A sleeping computer must not hold up the input behind the movements.
func TestRelativeSleepingHost(t *testing.T) {
	d, r := relativeDevice(t)
	n := full(t, d.rel)
	start := time.Now()
	for i := 0; i < 50; i++ {
		if err := d.Relative(0, 5, 5, 0); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < changeWait || took > 10*changeWait {
		t.Fatalf("50 movements took %v", took)
	}
	read(t, r, min(n, 4096)) // awake again
	if err := d.Relative(0, 5, 5, 0); err != nil || d.relIdle {
		t.Fatalf("still counts as asleep (%v)", err)
	}
}

func TestRelativeReleaseAndJiggle(t *testing.T) {
	d, r := relativeDevice(t)
	if err := d.Relative(2, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	read(t, r, 4)
	if moved, _ := d.Jiggle(0, true); moved {
		t.Fatal("moved while a button is held")
	}
	d.ReleaseAll()
	if b := read(t, r, 4); !bytes.Equal(b, make([]byte, 4)) {
		t.Fatalf("release: % x", b)
	}
	if moved, err := d.Jiggle(0, true); !moved || err != nil {
		t.Fatalf("moved %v, %v", moved, err)
	}
	if b := read(t, r, 8); !bytes.Equal(b, []byte{0, 2, 0, 0, 0, 0xfe, 0, 0}) {
		t.Fatalf("jiggle: % x", b)
	}
}
