// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSwitch makes a sysfs-like switch directory and a UDC.
func fakeSwitch(t *testing.T, ports string) (dir, udc string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "drv", "3-0058")
	udc = filepath.Join(root, "udc", "x.usb", "soft_connect")
	for _, d := range []string{dir, filepath.Dir(udc)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "port"), []byte("1\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "ports"), []byte(ports), 0o600)
	os.WriteFile(udc, nil, 0o600)
	switchGlob = filepath.Join(root, "drv", "*-0058")
	udcGlob = filepath.Join(root, "udc", "*", "soft_connect")
	switchPortFile = filepath.Join(root, "switch-port")
	switchUSBGap = 0
	noEDID(t)
	return dir, udc
}

// noEDID points the EDID files at nothing (display_test.go adds them).
func noEDID(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	ramEDIDGlob = filepath.Join(root, "none", "edid")
	flashEDIDGlob = filepath.Join(root, "none", "edid")
	displayModesFile = filepath.Join(root, "display-modes")
	displayWrittenFile = filepath.Join(root, "display-edid-written")
	loadedEDID = nil
}

func TestSwitchState(t *testing.T) {
	fakeSwitch(t, "1 1 0\n2 1 1\n3 0 0\n4 0 1\n")
	s, err := Switch()
	if err != nil {
		t.Fatal(err)
	}
	want := []SwitchPort{{1, true, false}, {2, true, true}, {3, false, false}, {4, false, true}}
	if !s.Present || s.Port != 1 || len(s.Ports) != 4 {
		t.Fatalf("state %+v", s)
	}
	for i, p := range s.Ports {
		if p != want[i] {
			t.Errorf("port %d: %+v, want %+v", i+1, p, want[i])
		}
	}
}

func TestSwitchAbsent(t *testing.T) {
	noEDID(t)
	switchGlob = filepath.Join(t.TempDir(), "none", "*-0058")
	switchPortFile = filepath.Join(t.TempDir(), "switch-port")
	if s, err := Switch(); err != nil || s.Present {
		t.Fatalf("state %+v, %v", s, err)
	}
	if _, err := SetSwitchPort(2); err == nil {
		t.Fatal("SetSwitchPort without a switch succeeded")
	}
	if err := RestoreSwitchPort(); err != nil {
		t.Fatal(err)
	}
}

func TestSwitchBadPorts(t *testing.T) {
	for _, text := range []string{"", "1 1 0\n2 1 1\n3 0 0\n", "1 1 0\n3 1 1\n2 0 0\n4 0 1\n", "1 2 0\n2 1 1\n3 0 0\n4 0 1\n", "junk"} {
		fakeSwitch(t, text)
		if _, err := Switch(); err == nil {
			t.Errorf("ports %q accepted", text)
		}
	}
}

func TestSetAndRestoreSwitchPort(t *testing.T) {
	dir, udc := fakeSwitch(t, "1 0 0\n2 0 0\n3 0 0\n4 0 0\n")
	for _, bad := range []int{0, 5, -1} {
		if _, err := SetSwitchPort(bad); err == nil {
			t.Errorf("port %d accepted", bad)
		}
	}
	if _, err := SetSwitchPort(3); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "port")); string(b) != "3" {
		t.Fatalf("port file %q", b)
	}
	if b, _ := os.ReadFile(switchPortFile); strings.TrimSpace(string(b)) != "3" {
		t.Fatalf("saved port %q", b)
	}
	// The USB device port is connected again afterwards.
	if b, _ := os.ReadFile(udc); string(b) != "connect" {
		t.Fatalf("soft_connect %q", b)
	}

	os.WriteFile(filepath.Join(dir, "port"), []byte("1\n"), 0o600) // as after a restart
	if err := RestoreSwitchPort(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "port")); string(b) != "3" {
		t.Fatalf("restored port file %q", b)
	}
	os.WriteFile(switchPortFile, []byte("9\n"), 0o600)
	if err := RestoreSwitchPort(); err == nil {
		t.Fatal("bad saved port accepted")
	}
}

// The computer is selected even if its display data can't be loaded.
func TestSwitchWithoutDisplayData(t *testing.T) {
	dir, _ := fakeSwitch(t, "1 1 1\n2 1 1\n3 0 0\n4 0 0\n")
	ram := fakeEDID(t, false)
	if err := os.Remove(ram); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ram, 0o700); err != nil { // can't be written
		t.Fatal(err)
	}
	var logged string
	old := Logf
	Logf = func(f string, a ...any) { logged += fmt.Sprintf(f, a...) }
	t.Cleanup(func() { Logf = old })
	if redetect, err := SetSwitchPort(2); err != nil || redetect {
		t.Fatalf("redetect %t, %v", redetect, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "port")); string(b) != "2" {
		t.Fatalf("port %q", b)
	}
	if !strings.Contains(logged, "EDID") {
		t.Fatalf("log %q", logged)
	}
}
