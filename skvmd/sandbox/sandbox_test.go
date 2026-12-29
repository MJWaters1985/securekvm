// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import (
	"debug/elf"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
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

// The filter must let the program run on this processor and refuse every
// call in Denied. It can't be removed again, so a child process gets it.
func TestSeccomp(t *testing.T) {
	const env = "SKVMD_TEST_SECCOMP"
	if os.Getenv(env) == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(exe, "-test.run=^TestSeccomp$", "-test.v")
		c.Env = append(os.Environ(), env+"=1")
		out, err := c.CombinedOutput()
		if strings.Contains(string(out), "SKIP-CHILD") {
			t.Skipf("no seccomp here: %s", out)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	if err := NoNewPrivs(); err != nil {
		t.Fatal(err)
	}
	if err := Seccomp(Denied); err != nil {
		t.Skip("SKIP-CHILD ", err)
	}
	if _, err := os.ReadFile("/proc/self/status"); err != nil {
		t.Fatalf("ordinary calls are refused too: %v", err)
	}
	for _, nr := range Denied {
		// Arguments no call accepts, in case one gets through
		if _, _, e := unix.RawSyscall6(nr, ^uintptr(0), ^uintptr(0), ^uintptr(0), ^uintptr(0), ^uintptr(0), ^uintptr(0)); e != unix.EPERM {
			t.Errorf("system call %d: %v, want EPERM", nr, e)
		}
	}
}
