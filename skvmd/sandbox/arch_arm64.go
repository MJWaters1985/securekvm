// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_AARCH64

// archDenied adds to Denied what only this architecture has.
var archDenied []uintptr
