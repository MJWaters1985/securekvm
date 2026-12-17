// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import (
	"debug/elf"
	"os"
	"testing"
)

// interpreter must agree with the ELF header of a real program: the test
// binary itself (static or dynamic, depending on the toolchain).
func TestInterpreter(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := interpreter(exe)
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dynamic := false
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			dynamic = true
		}
	}
	if dynamic && (got == "" || got[0] != '/') {
		t.Fatalf("interpreter(%s) = %q, want an absolute path", exe, got)
	}
	if !dynamic && got != "" {
		t.Fatalf("interpreter(%s) = %q for a static program", exe, got)
	}
}

func TestInterpreterNotELF(t *testing.T) {
	if _, err := interpreter("/proc/self/status"); err == nil {
		t.Fatal("interpreter accepted a file that is not ELF")
	}
}
