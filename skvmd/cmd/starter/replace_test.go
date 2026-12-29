// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bytes"
	"errors"
	"testing"
)

// fakeArea fails the first n writes.
type fakeArea struct {
	fail int
	has  string
	log  string
}

func (a *fakeArea) WriteHeadLast(d []byte, step func()) error {
	a.log += string(d[:1])
	a.has = ""
	step()
	if a.fail--; a.fail >= 0 {
		return errors.New("worn out")
	}
	a.has = string(d)
	return nil
}

func TestWriteOver(t *testing.T) {
	for _, c := range []struct {
		fail     int
		has, log string
	}{
		{0, "new", "n"}, {7, "new", "nnnnnnnn"}, {8, "old", "nnnnnnnno"}, {15, "old", "nnnnnnnnoooooooo"},
		{16, "new", "nnnnnnnnoooooooon"},
	} {
		a, fed := &fakeArea{fail: c.fail}, 0
		_, err := writeOver(a, []byte("new"), []byte("old"), func() { fed++ }, func() {})
		if a.has != c.has || a.log != c.log || (err == nil) != (c.has == "new") || fed < len(c.log) {
			t.Errorf("%d failures: has %q after %s, fed %d times, %v", c.fail, a.has, a.log, fed, err)
		}
	}
}

func TestForMemory(t *testing.T) {
	if len(fromFlash) != len(fromMem) {
		t.Fatal("the marks differ in length: the device tree would break")
	}
	img := []byte("kernel " + fromFlash + "\x00 tree")
	got, err := forMemory(img)
	if err != nil || len(got) != len(img) || !bytes.Contains(got, []byte(fromMem+"\x00")) || !bytes.Contains(img, []byte(fromFlash)) {
		t.Errorf("%q, %v", got, err)
	}
	for _, bad := range []string{"none", fromFlash + fromFlash} {
		if _, err := forMemory([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
