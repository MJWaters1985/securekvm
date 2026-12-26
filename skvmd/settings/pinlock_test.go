// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pinFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := pinLockFile, pinFailsFile
	t.Cleanup(func() { pinLockFile, pinFailsFile = a, b })
	pinLockFile, pinFailsFile = filepath.Join(dir, "lock"), filepath.Join(dir, "fails")
}

func TestPINLock(t *testing.T) {
	pinFiles(t)
	if p, err := LoadPINLock(); err != nil || p.On() || p.Timeout != 0 {
		t.Errorf("default: %+v, %v", p, err)
	}
	h, err := HashPIN("2580")
	if err != nil || strings.Contains(h, "2580") {
		t.Fatalf("%q, %v", h, err)
	}
	if err := SavePINLock(PINLock{Hash: h, Timeout: 5}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(pinLockFile); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
	p, err := LoadPINLock()
	if err != nil || !p.On() || p.Timeout != 5 || !PINMatches(p.Hash, "2580") || PINMatches(p.Hash, "2581") || PINMatches(p.Hash, "") {
		t.Errorf("saved: %+v, %v", p, err)
	}
	if SavePINLock(PINLock{Timeout: MaxPINTimeout + 1}) == nil || SavePINLock(PINLock{Timeout: -1}) == nil {
		t.Error("bad idle time saved")
	}
	// A damaged file must not open the lock.
	for _, bad := range []string{"", "{", `{"hash":"x","timeout":999}`} {
		if err := os.WriteFile(pinLockFile, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if p, err := LoadPINLock(); err == nil || !p.On() || PINMatches(p.Hash, "2580") || PINMatches(p.Hash, unreadable) {
			t.Errorf("%q: %+v, %v", bad, p, err)
		}
	}
}

func TestHashPINRefuses(t *testing.T) {
	for _, pin := range []string{"", "258", "258025802", "25a0", "٢٥٨٠", " 2580", "0000", "77777777", "1234", "3456789", "9876"} {
		if _, err := HashPIN(pin); err == nil {
			t.Errorf("%q accepted", pin)
		}
	}
	for _, pin := range []string{"1235", "1212", "90125678", "0011"} {
		if _, err := HashPIN(pin); err != nil {
			t.Errorf("%q: %v", pin, err)
		}
	}
}

func TestPINFails(t *testing.T) {
	pinFiles(t)
	for _, n := range []int{0, 1, 7, 0} {
		if err := SavePINFails(n); err != nil {
			t.Fatal(err)
		}
		if got := PINFails(); got != n {
			t.Errorf("%d, want %d", got, n)
		}
	}
}

func TestSetLocalPorts(t *testing.T) {
	dir := t.TempDir()
	old := switchGlob
	defer func() { switchGlob = old }()
	switchGlob = filepath.Join(dir, "*-0058")
	if SetLocalPorts(true, true) == nil {
		t.Error("no error without a switch")
	}
	sw := filepath.Join(dir, "3-0058")
	if err := os.Mkdir(sw, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"local_usb", "local_monitor"} {
		if err := os.WriteFile(filepath.Join(sw, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		usb, monitor bool
		want         string
	}{{true, true, "11"}, {false, true, "01"}, {false, false, "00"}} {
		if err := SetLocalPorts(c.usb, c.monitor); err != nil {
			t.Fatal(err)
		}
		u, _ := os.ReadFile(filepath.Join(sw, "local_usb"))
		m, _ := os.ReadFile(filepath.Join(sw, "local_monitor"))
		if string(u)+string(m) != c.want {
			t.Errorf("%s%s, want %s", u, m, c.want)
		}
	}
}
