// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

// fakeDevice uses pipes in place of /dev/hidgN.
func fakeDevice(t *testing.T) (*Device, *os.File, *os.File) {
	t.Helper()
	pipe := func() (*os.File, int) {
		var p [2]int
		if err := syscall.Pipe(p[:]); err != nil {
			t.Fatal(err)
		}
		return os.NewFile(uintptr(p[0]), "r"), p[1]
	}
	kr, kw := pipe()
	mr, mw := pipe()
	d := &Device{kbd: kw, mouse: mw, rel: -1}
	t.Cleanup(func() { d.Close(); kr.Close(); mr.Close() })
	return d, kr, mr
}

func read(t *testing.T, f *os.File, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := f.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestKeyboardReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	steps := []struct {
		usage byte
		down  bool
		want  []byte
	}{
		{0xe1, true, []byte{0x02, 0, 0, 0, 0, 0, 0, 0}},       // Left Shift down
		{0x04, true, []byte{0x02, 0, 0x04, 0, 0, 0, 0, 0}},    // A down
		{0x05, true, []byte{0x02, 0, 0x04, 0x05, 0, 0, 0, 0}}, // B down
		{0x04, false, []byte{0x02, 0, 0x05, 0, 0, 0, 0, 0}},   // A up
		{0xe1, false, []byte{0x00, 0, 0x05, 0, 0, 0, 0, 0}},   // Shift up
	}
	for i, s := range steps {
		if err := d.Key(s.usage, s.down); err != nil {
			t.Fatal(err)
		}
		if got := read(t, kr, 8); !bytes.Equal(got, s.want) {
			t.Fatalf("step %d: got % x want % x", i, got, s.want)
		}
	}
	d.ReleaseAll()
	if got := read(t, kr, 8); !bytes.Equal(got, make([]byte, 8)) {
		t.Fatalf("release all: % x", got)
	}
}

func TestRolloverLimit(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	for u := byte(0x04); u < 0x0a; u++ { // six keys
		if err := d.Key(u, true); err != nil {
			t.Fatal(err)
		}
		read(t, kr, 8)
	}
	if err := d.Key(0x0b, true); err != nil { // seventh is ignored, no report
		t.Fatal(err)
	}
	if len(d.keys) != 6 {
		t.Fatalf("%d keys pressed", len(d.keys))
	}
}

func TestDispatchValidation(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	bad := [][]byte{
		{}, {0x01}, {0x01, 1}, {0x01, 2, 0x04}, {0x01, 1, 0x03}, {0x01, 1, 0x66}, {0x01, 1, 0xe8},
		{0x02, 0, 0, 0, 0, 0}, {0x02, 0x20, 0, 0, 0, 0, 0}, {0x02, 0, 0x00, 0x80, 0, 0, 0},
		{0x03, 0}, {0x04}, {0x04, 0, 0, 0, 0, 0}, {0x04, 0x20, 0, 0, 0, 0, 0}, {0x05}, {0x01, 1, 0x04, 0},
	}
	for _, m := range bad {
		if err := Dispatch(d, m); err == nil {
			t.Fatalf("accepted malformed % x", m)
		}
	}
	if err := Dispatch(d, []byte{0x01, 1, 0x04}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, kr, 8); got[2] != 0x04 {
		t.Fatalf("key report % x", got)
	}
	if err := Dispatch(d, []byte{0x02, 0x01, 0xff, 0x3f, 0x00, 0x40, 0xff}); err != nil {
		t.Fatal(err)
	}
	want := []byte{0x01, 0xff, 0x3f, 0x00, 0x40, 0xff}
	if got := read(t, mr, 6); !bytes.Equal(got, want) {
		t.Fatalf("pointer report % x want % x", got, want)
	}
}

func TestDescriptorsWellFormed(t *testing.T) {
	// Every Collection (0xa1) must be closed (0xc0), walking short items.
	for name, d := range map[string][]byte{"keyboard": KeyboardDesc, "mouse": MouseDesc, "relative": RelativeDesc} {
		depth := 0
		for i := 0; i < len(d); {
			tag := d[i]
			size := int(tag & 0x03)
			if size == 3 {
				size = 4
			}
			switch tag & 0xfc {
			case 0xa0:
				depth++
			case 0xc0:
				depth--
			}
			i += 1 + size
			if i > len(d) {
				t.Fatalf("%s: truncated item", name)
			}
		}
		if depth != 0 {
			t.Fatalf("%s: unbalanced collections (%d)", name, depth)
		}
	}
}

// full makes the next writes to fd fail with EAGAIN, as f_hid does while the
// host hasn't taken the last report. It returns the bytes to read first.
func full(t *testing.T, fd int) int {
	t.Helper()
	if err := syscall.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		m, err := syscall.Write(fd, make([]byte, 4096))
		if errors.Is(err, syscall.EAGAIN) {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		n += m
	}
}

func TestChangesWaitForTheHost(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	d.buttons = 1
	kn, mn := full(t, d.kbd), full(t, d.mouse)
	drain := func(f *os.File, n int) {
		time.Sleep(5 * time.Millisecond)
		_, _ = io.CopyN(io.Discard, f, int64(n))
	}
	go drain(kr, kn)
	if err := d.Key(0x04, true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, kr, 8); got[2] != 0x04 {
		t.Fatalf("key report % x", got)
	}
	// A movement doesn't wait; the release after it does.
	start := time.Now()
	if err := d.Pointer(1, 7, 7, 0); err != nil || time.Since(start) > changeWait/2 {
		t.Fatalf("movement: %v after %v", err, time.Since(start))
	}
	go drain(mr, mn)
	if err := d.Pointer(0, 8, 8, 0); err != nil {
		t.Fatal(err)
	}
	if got := read(t, mr, 6); !bytes.Equal(got, []byte{0, 8, 0, 8, 0, 0}) {
		t.Fatalf("pointer report % x", got)
	}
}

func TestChangeGivesUpOnASleepingHost(t *testing.T) {
	d, _, _ := fakeDevice(t)
	full(t, d.kbd)
	start := time.Now()
	if err := d.Key(0x04, true); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < changeWait || took > 20*changeWait {
		t.Fatalf("took %v", took)
	}
}

func TestJiggle(t *testing.T) {
	d, _, mr := fakeDevice(t)
	jiggle := func(want bool, idle time.Duration) {
		t.Helper()
		if moved, err := d.Jiggle(idle, false); err != nil || moved != want {
			t.Fatalf("moved %v, err %v; want %v", moved, err, want)
		}
	}
	if err := d.Pointer(0, 1000, 500, 0); err != nil {
		t.Fatal(err)
	}
	read(t, mr, 6)
	jiggle(false, time.Hour) // just used
	jiggle(true, 0)
	for i, w := range [][]byte{MouseReport(0, 1040, 500, 0), MouseReport(0, 1000, 500, 0)} {
		if got := read(t, mr, 6); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
	jiggle(false, time.Hour) // it counts as use, so it isn't repeated at once

	d.x = MaxAbs // stays on the screen
	jiggle(true, 0)
	if got := read(t, mr, 6); !bytes.Equal(got, MouseReport(0, MaxAbs-jiggleStep, 500, 0)) {
		t.Fatalf("at the edge: % x", got)
	}
	read(t, mr, 6)

	d.buttons = 1
	jiggle(false, 0)
	d.buttons, d.mods = 0, 1
	jiggle(false, 0)
	d.mods, d.keys = 0, []byte{4}
	jiggle(false, 0)
	d.keys = nil
	d.Suspend() // while virtual media re-binds
	jiggle(true, 0)
}
