// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import (
	"fmt"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// Confine becomes another program: argv, run as this user with these
// capabilities (numbers below 32) and no others, now or later. It is for
// services that would otherwise run as root, and returns only on failure.
func Confine(name string, caps []uint, argv, env []string) error {
	uid, gid, err := Lookup(name)
	if err != nil {
		return err
	}
	if uid == 0 || gid == 0 {
		return fmt.Errorf("user %s is root", name)
	}
	var mask uint32
	for _, c := range caps {
		if c >= 32 {
			return fmt.Errorf("capability %d is not supported", c)
		}
		mask |= 1 << c
	}
	// What follows belongs to this thread, which then becomes the program.
	runtime.LockOSThread()
	for c := uintptr(0); ; c++ {
		has, _, e := unix.RawSyscall(unix.SYS_PRCTL, unix.PR_CAPBSET_READ, c, 0)
		if e != 0 {
			break // past the last one
		}
		if has == 1 && (c >= 32 || mask&(1<<c) == 0) {
			if err := unix.Prctl(unix.PR_CAPBSET_DROP, c, 0, 0, 0); err != nil {
				return fmt.Errorf("giving up capability %d: %w", c, err)
			}
		}
	}
	if err := unix.Prctl(unix.PR_SET_KEEPCAPS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("keepcaps: %w", err)
	}
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setresgid(gid, gid, gid); err != nil {
		return fmt.Errorf("setresgid: %w", err)
	}
	if err := syscall.Setresuid(uid, uid, uid); err != nil {
		return fmt.Errorf("setresuid: %w", err)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	data := [2]unix.CapUserData{{Effective: mask, Permitted: mask, Inheritable: mask}}
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("capset: %w", err)
	}
	for _, c := range caps {
		if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_RAISE, uintptr(c), 0, 0); err != nil {
			return fmt.Errorf("keeping capability %d: %w", c, err)
		}
	}
	if err := NoNewPrivs(); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	return fmt.Errorf("starting %s: %w", argv[0], syscall.Exec(argv[0], argv, env))
}
