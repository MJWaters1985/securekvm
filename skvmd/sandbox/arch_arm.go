// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_ARM

// archDenied adds to Denied what only this architecture has: 32-bit ARM's
// second set of identity calls and its 64-bit-time clock calls.
var archDenied = []uintptr{
	unix.SYS_SETUID32, unix.SYS_SETGID32, unix.SYS_SETREUID32, unix.SYS_SETREGID32,
	unix.SYS_SETRESUID32, unix.SYS_SETRESGID32, unix.SYS_SETFSUID32, unix.SYS_SETFSGID32,
	unix.SYS_SETGROUPS32, unix.SYS_CLOCK_SETTIME64, unix.SYS_CLOCK_ADJTIME64,
}
