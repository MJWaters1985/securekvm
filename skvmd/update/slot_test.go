// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// memSlot is a slot in memory. failAfter > 0 stops a root write that far in,
// as a power cut would; flip damages what was written.
type memSlot struct {
	root, boot []byte
	failAfter  int64
	flipRoot   bool
	flipBoot   bool
}

func (m *memSlot) ClearBoot() error { m.boot = nil; return nil }
func (m *memSlot) WriteRoot(n int64, r io.Reader) error {
	if m.boot != nil {
		return errors.New("the slot could be started while its root is written")
	}
	if m.failAfter > 0 {
		m.root, _ = io.ReadAll(io.LimitReader(r, m.failAfter))
		return errors.New("power cut")
	}
	var err error
	m.root, err = io.ReadAll(io.LimitReader(r, n))
	if m.flipRoot {
		m.root[len(m.root)/2] ^= 1
	}
	return err
}
func (m *memSlot) WriteBoot(n int64, r io.Reader) error {
	var err error
	m.boot, err = io.ReadAll(io.LimitReader(r, n))
	if m.flipBoot {
		m.boot[len(m.boot)/2] ^= 1
	}
	return err
}
func (m *memSlot) ReadRoot() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(m.root)), nil
}
func (m *memSlot) ReadBoot() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(m.boot)), nil
}

func TestCounted(t *testing.T) {
	root := newRoot(t, "root")
	certPEM, key := newSigner(t, root, signerOpts{})
	imgs, p := images(), policy(root)
	b, err := Open(bytes.NewReader(bundle(t, certPEM, key, manifestFor(imgs), imgs, nil)), p)
	if err != nil {
		t.Fatal(err)
	}
	last, calls := 0.0, 0
	s := new(memSlot)
	if err := InstallSlot(b, Counted(s, b, "b", func(d float64) {
		if d < last || d > 1 {
			t.Errorf("from %v to %v", last, d)
		}
		last = d
		calls++
	}), "b", p); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.root, imgs["rootfs.squashfs"]) || last < 0.95 || calls < 4 {
		t.Errorf("ended at %v after %d calls", last, calls)
	}
}

func TestInstallSlot(t *testing.T) {
	root := newRoot(t, "root")
	certPEM, key := newSigner(t, root, signerOpts{})
	imgs, p := images(), policy(root)
	install := func(s *memSlot, slot string, mutate func([]tmember) []tmember) error {
		s.boot = []byte("the old version")
		b, err := Open(bytes.NewReader(bundle(t, certPEM, key, manifestFor(imgs), imgs, mutate)), p)
		if err != nil {
			t.Fatal(err)
		}
		return InstallSlot(b, s, slot, p)
	}
	for _, slot := range []string{"a", "b"} {
		s := new(memSlot)
		if err := install(s, slot, nil); err != nil {
			t.Fatal(slot, err)
		}
		if !bytes.Equal(s.root, imgs["rootfs.squashfs"]) {
			t.Fatal("root filesystem differs")
		}
		b, k, err := OpenBoot(bytes.NewReader(append(s.boot, 0xff, 0xff)), p, "boot-"+slot+".img")
		if err != nil || !bytes.Equal(k, imgs["boot-"+slot+".img"]) || b.Manifest.Version != "v0.1.0" {
			t.Fatal("the start program would refuse it:", err)
		}
	}
	// Whatever goes wrong before the kernel is written leaves a slot that can't start.
	damage := func(i int) func([]tmember) []tmember {
		return func(ms []tmember) []tmember {
			d := bytes.Clone(ms[i].data)
			d[7] ^= 1
			ms[i].data = d
			return ms
		}
	}
	for why, c := range map[string]struct {
		s *memSlot
		m func([]tmember) []tmember
	}{
		"power cut":            {&memSlot{failAfter: 1000}, nil},
		"bad flash":            {&memSlot{flipRoot: true}, nil},
		"damaged root":         {new(memSlot), damage(3)},
		"damaged other kernel": {new(memSlot), damage(4)},
		"damaged kernel":       {new(memSlot), damage(5)},
		"extra member":         {new(memSlot), func(ms []tmember) []tmember { return append(ms, tmember{"x", []byte("x")}) }},
	} {
		if err := install(c.s, "a", c.m); err == nil {
			t.Error(why, "accepted")
		}
		if c.s.boot != nil {
			t.Error(why, "left a kernel to start")
		}
	}
	s := &memSlot{flipBoot: true}
	if err := install(s, "a", nil); err == nil {
		t.Error("a kernel that doesn't read back was accepted")
	}
	if _, _, err := OpenBoot(bytes.NewReader(s.boot), p, "boot-a.img"); err == nil {
		t.Error("the start program would start a damaged kernel")
	}
	if err := install(new(memSlot), "c", nil); err == nil {
		t.Error("slot c accepted")
	}
}
