// SPDX-License-Identifier: GPL-2.0-only

// Command starter is the first program of the small start system: it checks
// the two firmware slots and starts one of them (see package slots).
//
// As process 1 it starts a slot. Otherwise:
//
//	starter show     print what is known about the slots
//	starter ok       the running firmware works: use its slot from now on
//	starter try a|b  start this slot next
//
// On the vendor's firmware (see install.go):
//
//	starter prepare BUNDLE START.IMG  get everything ready to install at the next start
package main

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"skvmd/screen"
	"skvmd/slots"
	"skvmd/update"
)

const (
	rootsDir   = "/etc/update-roots"
	board      = "rmq1"
	partition  = "skvm"
	vidOffset  = 4096       // where UBI keeps its second header: one flash page
	loadAt     = 0x42000000 // 32 MB into memory, clear of where a kernel unpacks to
	watchdogS  = 60         // from starting a slot until its own watchdog takes over
	rescuePath = "/rescue"  // run when no slot can be started
)

var log = func(f string, a ...any) { fmt.Printf(f+"\n", a...) }

func main() {
	if os.Getpid() == 1 {
		start()
	}
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "starter:", err)
		os.Exit(1)
	}
}

func command(args []string) error {
	if len(args) == 3 && args[0] == "prepare" {
		return prepare(args[1], args[2])
	}
	if err := slots.Attach(partition, vidOffset); err != nil {
		return err
	}
	s, err := slots.Load()
	switch {
	case len(args) == 1 && args[0] == "show":
		if err != nil {
			fmt.Println("no readable state:", err)
		}
	case len(args) == 1 && args[0] == "ok":
		if err != nil { // nothing says which slot this is
			return err
		}
		s.Works()
		if err := s.Save(); err != nil {
			return err
		}
	case len(args) == 2 && args[0] == "try" && (args[1] == "a" || args[1] == "b"):
		s.Try(int(args[1][0] - 'a'))
		if err := s.Save(); err != nil {
			return err
		}
	default:
		return errors.New("use: show | ok | try a|b | prepare BUNDLE START.IMG")
	}
	fmt.Printf("preferred %s, started last %s\n", slots.Name(s.Preferred), slots.Name(s.Last))
	if r := s.Replace; r != nil {
		fmt.Printf("new start program, number %d: %s %s\n", r.Number, r.Phase, r.Note)
	}
	for i, x := range s.Slot {
		fmt.Printf("slot %s: %d of %d attempts used %s\n", slots.Name(i), x.Tries, slots.MaxTries, x.Note)
	}
	return nil
}

// start never returns.
func start() {
	defer func() {
		if r := recover(); r != nil {
			log("starter: %v", r)
		}
		reboot(syscall.LINUX_REBOOT_CMD_RESTART)
	}()
	for _, m := range [][2]string{{"devtmpfs", "/dev"}, {"proc", "/proc"}, {"sysfs", "/sys"}} {
		_ = os.MkdirAll(m[1], 0o755)
		_ = syscall.Mount(m[0], m[1], m[0], 0, "")
	}
	if k, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0); err == nil {
		log = func(f string, a ...any) { fmt.Fprintf(k, "<5>starter: "+f+"\n", a...) }
	}
	feed := watchdog()
	show.begin()
	run(feed)
	log("no slot can be started")
	show.message("Can't start", "Neither firmware slot works. Trying again.")
	if _, err := os.Stat(rescuePath); err != nil {
		// Nothing else to turn to. Both slots may only have been switched off
		// too early a few times, so allow them their attempts again.
		if s, err := slots.Load(); err == nil {
			for i := range s.Slot {
				s.Slot[i].Tries = 0
			}
			if err := s.Save(); err != nil {
				log("%v", err)
			}
		}
		time.Sleep(10 * time.Second) // readable on the console; spares the flash
		return
	}
	if err := exec.Command(rescuePath).Run(); err != nil {
		log("rescue: %v", err)
	}
}

// watchdog starts the hardware watchdog and returns a function that feeds
// it. It isn't fed on a timer: a start program that is stuck must not live.
func watchdog() func() {
	f, err := os.OpenFile("/dev/watchdog0", os.O_WRONLY, 0)
	if err != nil {
		log("watchdog: %v", err)
		return func() {}
	}
	t := int32(watchdogS)
	const setTimeout = 0xc0045706 // WDIOC_SETTIMEOUT
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), setTimeout, uintptr(unsafe.Pointer(&t))); e != 0 || t != watchdogS {
		log("watchdog: timeout is %d s (%v)", t, e)
	}
	// Linux stops the watchdog when it hands over to another kernel, unless told not to.
	if b, _ := os.ReadFile("/sys/module/watchdog/parameters/stop_on_reboot"); strings.TrimSpace(string(b)) != "0" {
		log("watchdog: stop_on_reboot is %q: a slot that hangs would not be noticed", strings.TrimSpace(string(b)))
	}
	return func() { _, _ = f.Write([]byte{0}) }
}

func run(feed func()) {
	feed()
	p, err := policy()
	if err != nil {
		log("%v", err)
		return
	}
	switch err := install(p, feed); {
	case err == nil, errors.Is(err, errNoBundle):
		// This program is what the bootloader must start from now on.
		if err := setBootable("recovery"); err != nil {
			log("%v", err)
		}
	case errors.Is(err, errUntouched):
		log("installation: %v", err)
		if err := setBootable("normal"); err != nil {
			log("%v", err)
		}
		log("starting what was there before")
		show.message("Not installed", "The new firmware was refused. The old one starts again.")
		time.Sleep(10 * time.Second) // readable
		reboot(syscall.LINUX_REBOOT_CMD_RESTART)
	default: // the next start tries again
		log("installation: %v", err)
		show.message("Not finished", "The installation failed. Trying again.")
		time.Sleep(10 * time.Second)
		reboot(syscall.LINUX_REBOOT_CMD_RESTART)
	}
	show.starting()
	if err := slots.Attach(partition, vidOffset); err != nil {
		log("%v", err)
		return
	}
	s, err := slots.Load()
	if err != nil {
		log("fresh start: %v", err)
	}
	show.rotate(s.Rotation)
	saveLogo(s.Rotation, feed)
	replace(s, p, feed)
	show.step(screen.BootChecked, 1700*time.Millisecond)
	for _, i := range s.Order() {
		feed()
		began := time.Now()
		if err := try(s, i, p, feed, began); err != nil {
			log("slot %s: %v", slots.Name(i), err)
			s.Slot[i].Note = err.Error()
			if err := s.Save(); err != nil {
				log("%v", err)
			}
		}
	}
	for i, x := range s.Slot {
		log("slot %s: %d of %d attempts used %s", slots.Name(i), x.Tries, slots.MaxTries, x.Note)
	}
}

// try starts slot i. It returns only if that wasn't possible.
func try(s *slots.State, i int, p update.Policy, feed func(), began time.Time) error {
	f, err := slots.OpenSlot(i)
	if err != nil {
		return err
	}
	b, kernel, err := update.OpenBoot(f, p, "boot-"+slots.Name(i)+".img")
	f.Close()
	if err != nil {
		return err
	}
	feed()
	if err := load(kernel); err != nil {
		return err
	}
	s.Started(i)
	if err := s.Save(); err != nil {
		log("%v", err) // better an uncounted start than none
	}
	log("starting slot %s, version %s, attempt %d, checked in %v", slots.Name(i), b.Manifest.Version, s.Slot[i].Tries, time.Since(began).Round(time.Millisecond))
	feed()
	return fmt.Errorf("not started: %w", reboot(syscall.LINUX_REBOOT_CMD_KEXEC))
}

// load gives the kernel image (a zImage with its device tree appended) to
// the running kernel, ready to be started.
func load(image []byte) error {
	const sysKexecLoad = 347 // 32-bit ARM
	if runtime.GOARCH != "arm" {
		return errors.New("only for 32-bit ARM")
	}
	if len(image) < 0x40 || string(image[0x24:0x28]) != "\x18\x28\x6f\x01" {
		return errors.New("not a kernel image")
	}
	page := os.Getpagesize()
	seg := struct{ buf, size, mem, memsize uintptr }{
		uintptr(unsafe.Pointer(&image[0])), uintptr(len(image)), loadAt, uintptr((len(image) + page - 1) / page * page)}
	_, _, e := syscall.Syscall6(sysKexecLoad, loadAt, 1, uintptr(unsafe.Pointer(&seg)), 0, 0, 0)
	runtime.KeepAlive(image)
	if e != 0 {
		return fmt.Errorf("loading the kernel: %w", e)
	}
	return nil
}

func reboot(how int) error { return syscall.Reboot(how) }

func policy() (update.Policy, error) {
	p := update.Policy{Board: board, Revoked: map[string]bool{}, Roots: x509.NewCertPool()}
	files, _ := filepath.Glob(rootsDir + "/*.pem")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return p, err
		}
		blk, _ := pem.Decode(b)
		if blk == nil {
			return p, fmt.Errorf("%s: no certificate", f)
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return p, fmt.Errorf("%s: %w", f, err)
		}
		p.Roots.AddCert(c)
	}
	if b, err := os.ReadFile(rootsDir + "/revoked"); err == nil {
		for _, l := range strings.Fields(string(b)) {
			p.Revoked[strings.ToLower(l)] = true
		}
	}
	dt, err := os.ReadFile("/proc/device-tree/compatible")
	if err != nil {
		return p, err
	}
	for _, c := range strings.Split(string(dt), "\x00") {
		if c != "" {
			p.Compatible = append(p.Compatible, c)
		}
	}
	return p, nil
}
