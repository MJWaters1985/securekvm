// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"skvmd/flash"
	"skvmd/slots"
	"skvmd/update"
)

// Installing over the vendor's firmware. It runs from the partition that has
// to be replaced, so it only prepares ("starter prepare", run by
// scripts/install-rmq1.sh): the update bundle goes to the media partition,
// this start program to recovery, and the bootloader is told to start
// recovery. The start program then finds the bundle and installs it. A power
// cut at any point before that is done starts the installation again.
//
// The start program stays in recovery and the bootloader keeps starting that:
// it takes a plain kernel only from there. What it starts from the kernel
// partition has to be packed in the chip maker's own format. That partition
// keeps the vendor's kernel, which is of no use without its root file system.
const (
	partMedia    = "media"
	partRecovery = "recovery"
	partEnv      = "env"
	partStockFS  = "rootfs" // our "skvm" under the vendor's kernel
)

// The partition tables this was made for: the vendor's up to version 1.8 and
// since 1.10. They differ after "media", which starts at the same place.
const (
	stockLayout = "spl:100000 ddrinit:80000 uboot:100000 env:80000 logo:200000 factory:100000 " +
		"dtb:80000 kernel:c00000 recovery:c00000 "
	stockLayout1 = stockLayout + "media:3c00000 rootfs:19f00000"
	stockLayout2 = stockLayout + "media:5500000 rootfs:af00000 userdata:d700000"
	// mediaSize is what the start program's kernel sees of the media partition.
	mediaSize = 0x3c00000
)

func layoutOf(table string) string {
	var l []string
	for _, line := range strings.Split(table, "\n") {
		f := strings.SplitN(line, " ", 4)
		if len(f) == 4 && strings.HasPrefix(f[0], "mtd") && f[2] == "00040000" {
			l = append(l, strings.Trim(f[3], `"`)+":"+strings.TrimLeft(f[1], "0"))
		}
	}
	return strings.Join(l, " ")
}

func knownLayout(l string) bool {
	for _, k := range []string{stockLayout1, stockLayout2} {
		if l == k || strings.HasSuffix(l, " "+k) {
			return true
		}
	}
	return false
}

// prepare runs on the vendor's firmware.
func prepare(bundle, start string) error {
	table, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return err
	}
	// The vendor's kernel may list the whole flash first.
	if l := layoutOf(string(table)); !knownLayout(l) {
		return fmt.Errorf("unexpected flash layout: %s", l)
	}
	if err := releaseMedia(); err != nil {
		return err
	}
	kernel, err := os.ReadFile(start)
	if err != nil {
		return err
	}
	image, err := flash.BootImage(kernel)
	if err != nil {
		return err
	}
	f, err := os.Open(bundle)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	digest := [32]byte(h.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	none := func() {}

	m, err := flash.Open(partMedia, true)
	if err != nil {
		return err
	}
	defer m.Close()
	m.Size = min(m.Size, mediaSize)
	fmt.Println("writing the firmware to the media partition")
	head := flash.PendingHeader(size, digest)
	if err := m.Write(io.MultiReader(strings.NewReader(string(head)), f), int64(len(head))+size, none); err != nil {
		return err
	}
	if _, err := pending(m); err != nil {
		return err
	}
	r, err := flash.Open(partRecovery, true)
	if err != nil {
		return err
	}
	defer r.Close()
	fmt.Println("writing the start program to the recovery partition")
	if err := r.WriteChecked(image, none); err != nil {
		return err
	}
	return setBootable("recovery")
}

// setBootable changes the bootloader's setting, if it is a different one.
func setBootable(value string) error {
	e, err := flash.Open(partEnv, true)
	if err != nil {
		return err
	}
	defer e.Close()
	old := make([]byte, e.Size)
	if _, err := io.ReadFull(e.Reader(), old); err != nil {
		return err
	}
	b, changed, err := flash.SetBootable(old, value)
	if err != nil || !changed {
		return err
	}
	return e.WriteChecked(b, func() {})
}

var (
	errNoBundle = errors.New("nothing to install")
	// errUntouched: refused before anything was erased
	errUntouched = errors.New("nothing was changed")
)

// pending checks the bundle in the media partition against its header and
// returns its size; errNoBundle if there is none.
func pending(m *flash.Part) (int64, error) {
	r := m.Reader()
	size, want, ok, err := flash.Pending(r)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errNoBundle
	}
	h := sha256.New()
	if _, err := io.CopyN(h, r, size); err != nil {
		return 0, err
	}
	if [32]byte(h.Sum(nil)) != want {
		return 0, errors.New("the bundle in the media partition is damaged")
	}
	return size, nil
}

// feeding feeds the watchdog as data goes through.
type feeding struct {
	r    io.Reader
	feed func()
	n    int
}

func (f *feeding) Read(b []byte) (int, error) {
	n, err := f.r.Read(b)
	if f.n += n; f.n > 1<<20 {
		f.n = 0
		f.feed()
	}
	return n, err
}

// Where the bar stands during an installation.
const (
	installChecked = 12
	installErased  = 22
	installSlot    = 38 // for each of the two
)

// install installs the bundle that prepare left, if there is one. Nothing is
// erased before the whole bundle has been checked.
func install(p update.Policy, feed func()) error {
	m, err := flash.Open(partMedia, true)
	if err != nil {
		return errors.Join(err, errNoBundle)
	}
	defer m.Close()
	open := func() (*update.Bundle, error) {
		r := m.Reader()
		if _, _, _, err := flash.Pending(r); err != nil {
			return nil, err
		}
		return update.OpenNoClock(&feeding{r: r, feed: feed}, p)
	}
	r := m.Reader()
	if _, _, ok, err := flash.Pending(r); err != nil || !ok {
		if err == nil && damaged(m) && !installed() {
			return errors.Join(errors.New("the bundle in the media partition has no header"), errUntouched)
		}
		return errors.Join(err, errNoBundle)
	}
	show.installing("Checking the firmware")
	show.step(installChecked, 10*time.Second)
	feed()
	version, err := check(open)
	if err != nil {
		// Forget the bundle, or this would go on for ever.
		return errors.Join(err, m.WriteChecked(make([]byte, m.Page), feed), errUntouched)
	}
	log("installing version %s", version)

	s, err := flash.Open(partition, true)
	if err != nil {
		return err
	}
	show.installing("Clearing the flash")
	blocks := int64(0)
	err = s.Erase(func() {
		feed()
		blocks++
		show.part(installChecked, installErased, float64(blocks*s.Block)/float64(s.Size))
	})
	s.Close()
	if err != nil {
		return err
	}
	if err := slots.Attach(partition, vidOffset); err != nil {
		return err
	}
	if err := slots.Create(); err != nil {
		return err
	}
	feed()
	for i := range 2 {
		b, err := open()
		if err != nil {
			return err
		}
		show.installing("Writing slot " + strings.ToUpper(slots.Name(i)))
		from := installErased + i*installSlot
		store := update.Counted(slots.Volumes(i), b, slots.Name(i), func(done float64) { show.part(from, from+installSlot, done) })
		if err := update.InstallSlot(b, store, slots.Name(i), p); err != nil {
			return fmt.Errorf("slot %s: %w", slots.Name(i), err)
		}
		feed()
		log("slot %s written", slots.Name(i))
	}
	if err := new(slots.State).Save(); err != nil {
		return err
	}

	// Done: from here on it must not start again.
	if err := m.WriteChecked(make([]byte, m.Page), feed); err != nil {
		return err
	}
	log("installed")
	return nil
}

// damaged reports whether something else than a forgotten bundle is in the
// media partition: that leaves zeros, or erased flash if it was cut short.
func damaged(m *flash.Part) bool {
	b := make([]byte, m.Page)
	if _, err := io.ReadFull(m.Reader(), b); err != nil {
		return false
	}
	return len(bytes.Trim(b, "\x00")) > 0 && len(bytes.Trim(b, "\xff")) > 0
}

// installed reports whether the slots are there.
func installed() bool {
	return slots.Attach(partition, vidOffset) == nil && slots.Exist()
}

// check reads the whole bundle: its signature and every file in it.
func check(open func() (*update.Bundle, error)) (string, error) {
	b, err := open()
	if err != nil {
		return "", err
	}
	for {
		_, r, err := b.Next()
		if err == io.EOF {
			return b.Manifest.Version, nil
		}
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(io.Discard, r); err != nil {
			return "", err
		}
	}
}
