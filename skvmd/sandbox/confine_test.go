// SPDX-License-Identifier: GPL-2.0-only

package sandbox

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Needs root with CAP_NET_ADMIN and CAP_NET_RAW, as in a container.
func TestConfine(t *testing.T) {
	if os.Getenv("CONFINE_CHILD") == "1" {
		t.Fatal(Confine("nobody", []uint{unix.CAP_NET_ADMIN, unix.CAP_NET_RAW},
			[]string{"/bin/cat", "/proc/self/status"}, nil))
	}
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfine$")
	cmd.Env = append(os.Environ(), "CONFINE_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s := strings.ReplaceAll(string(out), "\t", " ")
	for _, want := range []string{"NoNewPrivs: 1", "CapInh: 0000000000003000", "CapPrm: 0000000000003000",
		"CapEff: 0000000000003000", "CapBnd: 0000000000003000", "CapAmb: 0000000000003000"} {
		if !strings.Contains(s, want+"\n") {
			t.Errorf("no %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "Uid: 0 ") || strings.Contains(s, "Gid: 0 ") {
		t.Errorf("still root:\n%s", s)
	}
}

func TestConfineRefuses(t *testing.T) {
	if err := Confine("root", nil, []string{"/bin/true"}, nil); err == nil {
		t.Error("root accepted")
	}
	if err := Confine("nobody", []uint{40}, []string{"/bin/true"}, nil); err == nil {
		t.Error("capability 40 accepted")
	}
}
