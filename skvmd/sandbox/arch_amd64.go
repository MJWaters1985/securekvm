// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_X86_64 // no device; for the tests

var deniedArch []uintptr
