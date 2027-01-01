// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func mustLayout(t *testing.T, id string) layout {
	t.Helper()
	l, ok := findLayout(id)
	if !ok {
		t.Fatalf("no layout %q", id)
	}
	return l
}

func TestTypeTextReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	n := 0
	if err := typeText(context.Background(), d, mustLayout(t, "us"), "aA!\n", 0, func(i int) { n = i }); err != nil {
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
	// Each key stroke types one character, and every layout types at least
	// printable ASCII, tab and newline.
	for id, extra := range map[string]string{"us": "", "uk": "£¬€"} {
		l := mustLayout(t, id)
		seen := map[stroke]rune{}
		for _, r := range l.chars() {
			st := l.keys[r]
			if prev, dup := seen[st]; dup {
				t.Fatalf("%s: %q and %q share a key stroke", id, prev, r)
			}
			seen[st] = r
		}
		want := "\t\n" + extra
		for r := ' '; r <= '~'; r++ {
			want += string(r)
		}
		if u := l.unsupported(want); len(u) > 0 {
			t.Fatalf("%s can't type %q", id, u)
		}
		if len(seen) != len([]rune(want)) {
			t.Fatalf("%s: %d characters, want %d", id, len(seen), len([]rune(want)))
		}
	}
}

func TestUnsupportedAndNormalize(t *testing.T) {
	got := mustLayout(t, "us").unsupported("héllo€ wörld é\x01")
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
	if _, err := ty.Start("", "us", false, nil); err == nil {
		t.Fatal("accepted empty text")
	}
	if _, err := ty.Start(string(bytes.Repeat([]byte("a"), MaxTypeLen+1)), "", false, nil); err == nil {
		t.Fatal("accepted text over the limit")
	}
	var ue *UnsupportedError
	if _, err := ty.Start("naïve", "uk", false, nil); !errors.As(err, &ue) || ue.Chars[0] != "ï" {
		t.Fatalf("unsupported: %v", err)
	}
	if _, err := ty.Start("a", "xx", false, nil); !errors.Is(err, ErrLayout) {
		t.Fatalf("unknown layout: %v", err)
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
	if _, err := ty.Start(string(bytes.Repeat([]byte("x"), 500)), "", true, func(s TypeStatus) { ended <- s }); err != nil {
		t.Fatal(err)
	}
	if _, err := ty.Start("y", "", false, nil); !errors.Is(err, ErrBusy) {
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
	err := typeText(context.Background(), d, mustLayout(t, "us"), "a", 0, func(int) {})
	if !errors.Is(err, errNotReading) {
		t.Fatalf("got %v", err)
	}
}

func TestComboReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	// Ctrl+Alt+Delete
	if err := pressCombo(context.Background(), d, []byte{0xe0, 0xe2, 0x4c}, 0); err != nil {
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

// Before the keyboard goes to another computer: nothing of the paste follows.
func TestStop(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	var got []byte
	read := make(chan struct{})
	go func() {
		defer close(read)
		got, _ = io.ReadAll(kr)
	}()
	go func() { _, _ = io.Copy(io.Discard, mr) }()
	ty := NewTyper(d)
	ended := make(chan TypeStatus, 1)
	if _, err := ty.Start(strings.Repeat("a", 500), "us", false, func(st TypeStatus) { ended <- st }); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	ty.Stop()
	if took := time.Since(start); took > stopWait/2 {
		t.Errorf("took %v", took)
	}
	if st := <-ended; !st.Cancelled || st.Done == 0 || st.Done == st.Total {
		t.Fatalf("status %+v", st)
	}
	ty.Stop() // with nothing to stop
	if _, err := ty.Start("b", "us", false, nil); !errors.Is(err, ErrSwitching) {
		t.Errorf("a paste during the switch: %v", err)
	}
	ty.Resume(0)
	if err := ty.Combo([]byte{0x05}); !errors.Is(err, ErrSwitching) {
		t.Errorf("a combination during the other switch: %v", err)
	}
	ty.Resume(100 * time.Millisecond)
	if err := ty.Combo([]byte{0x05}); !errors.Is(err, ErrSwitching) {
		t.Errorf("a combination right after it: %v", err)
	}
	time.Sleep(110 * time.Millisecond)
	if err := ty.Combo([]byte{0xe0}); err != nil {
		t.Errorf("a combination later: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	d.Close() // ends the reader
	<-read
	if n := bytes.Count(got, []byte{0, 0, 0x04, 0, 0, 0, 0, 0}); n == 0 || n > 20 {
		t.Fatalf("%d keys pressed", n)
	}
	if !bytes.HasSuffix(got, make([]byte, 8)) {
		t.Fatal("a key stayed down")
	}
}

// slowDevice has a keyboard that holds one report until the computer takes
// it, as f_hid does.
func slowDevice(t *testing.T) (*Device, *os.File) {
	t.Helper()
	var p [2]int
	if err := syscall.Pipe2(p[:], syscall.O_DIRECT|syscall.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	const setPipeSize = 1031
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(p[1]), setPipeSize, 1); e != 0 {
		t.Fatal(e)
	}
	r := os.NewFile(uintptr(p[0]), "r")
	d := &Device{kbd: p[1], mouse: -1, rel: -1}
	t.Cleanup(func() { d.Close(); r.Close() })
	return d, r
}

// A computer that hardly reads its keyboard: Stop gives up waiting, and even
// then nothing but released keys comes after it.
func TestStopSlowComputer(t *testing.T) {
	for name, start := range map[string]func(*Typer){
		"paste": func(ty *Typer) { _, _ = ty.Start("ABCDEF", "us", false, nil) },
		"keys":  func(ty *Typer) { go ty.Combo([]byte{0xe0, 0xe2, 0x04, 0x05, 0x06, 0x07, 0x08}) },
	} {
		t.Run(name, func(t *testing.T) {
			d, r := slowDevice(t)
			ty := NewTyper(d)
			start(ty)
			take := func(wait time.Duration) []byte {
				b := make([]byte, 8)
				_ = r.SetReadDeadline(time.Now().Add(wait))
				if n, _ := r.Read(b); n != 8 {
					return nil
				}
				return b
			}
			for i := 0; i < 2; i++ {
				time.Sleep(300 * time.Millisecond)
				take(time.Second)
			}
			stopped := make(chan struct{})
			go func() { ty.Stop(); close(stopped) }()
			time.Sleep(300 * time.Millisecond)
			take(time.Second)
			<-stopped
			take(10 * time.Millisecond) // written before Stop: the old computer's
			for i := 0; i < 8; i++ {
				if b := take(200 * time.Millisecond); b != nil && !bytes.Equal(b, make([]byte, 8)) {
					t.Fatalf("after Stop: % x", b)
				}
			}
		})
	}
}

// A paste that fails with Shift down lets go of it.
func TestFailedPasteReleases(t *testing.T) {
	d, r := slowDevice(t)
	ended := make(chan error, 1)
	go func() {
		ended <- typeText(context.Background(), d, mustLayout(t, "us"), "A", 0, func(int) {})
	}()
	time.Sleep(600 * time.Millisecond) // Shift is waiting, the key gives up
	b := make([]byte, 8)
	if _, err := io.ReadFull(r, b); err != nil || b[0] != 0x02 {
		t.Fatalf("% x, %v", b, err)
	}
	if _, err := io.ReadFull(r, b); err != nil || !bytes.Equal(b, make([]byte, 8)) {
		t.Fatalf("% x, %v", b, err)
	}
	if err := <-ended; !errors.Is(err, errNotReading) {
		t.Fatal(err)
	}
}

// A live key that slips in between Stop and the switch is not still held
// for the new computer.
func TestResumeForgetsKeys(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	go func() { _, _ = io.Copy(io.Discard, kr) }()
	go func() { _, _ = io.Copy(io.Discard, mr) }()
	ty := NewTyper(d)
	ty.Stop()
	if err := d.Key(0x04, true); err != nil {
		t.Fatal(err)
	}
	ty.Resume(0)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.keys) != 0 || d.mods != 0 || d.buttons != 0 {
		t.Fatalf("still held: % x, %x, %x", d.keys, d.mods, d.buttons)
	}
}

// Live input is dropped during a switch and just after it.
func TestLiveDuringSwitch(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	go func() { _, _ = io.Copy(io.Discard, kr) }()
	go func() { _, _ = io.Copy(io.Discard, mr) }()
	ty := NewTyper(d)
	held := func() int {
		if err := ty.Live([]byte{msgKey, 1, 0x04}); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.keys)
	}
	ty.Stop()
	if held() != 0 {
		t.Fatal("a key went through during the switch")
	}
	ty.Resume(50 * time.Millisecond)
	if held() != 0 {
		t.Fatal("a key went through right after the switch")
	}
	time.Sleep(60 * time.Millisecond)
	if held() != 1 {
		t.Fatal("keys stay blocked")
	}
}
