// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func fakeZones(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	zoneinfoDir = filepath.Join(root, "zoneinfo")
	localtimeLink = filepath.Join(root, "data", "localtime")
	os.MkdirAll(filepath.Join(zoneinfoDir, "America"), 0o755)
	os.MkdirAll(filepath.Dir(localtimeLink), 0o700)
	os.WriteFile(filepath.Join(zoneinfoDir, "America", "New_York"), []byte("TZif2..."), 0o644)
	os.WriteFile(filepath.Join(zoneinfoDir, "Bogus"), []byte("not a zone"), 0o644)
	restartSyslog = func() error { return nil }
}

func TestTimezone(t *testing.T) {
	fakeZones(t)
	if tz := Timezone(); tz != "UTC" {
		t.Fatalf("default %q", tz)
	}
	if err := SetTimezone("America/New_York"); err != nil {
		t.Fatal(err)
	}
	if tz := Timezone(); tz != "America/New_York" {
		t.Fatalf("got %q", tz)
	}
	target, _ := os.Readlink(localtimeLink)
	if target != filepath.Join(zoneinfoDir, "America/New_York") {
		t.Fatalf("link %q", target)
	}
	for _, bad := range []string{"Bogus", "America/Nowhere", "../etc/passwd", "America/../America/New_York",
		"/etc/passwd", "America", "a b"} {
		if err := SetTimezone(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if tz := Timezone(); tz != "America/New_York" {
		t.Fatalf("changed by a refused name: %q", tz)
	}
	if err := SetTimezone("UTC"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(localtimeLink); !os.IsNotExist(err) {
		t.Fatal("UTC kept the link")
	}
	if tz := Timezone(); tz != "UTC" {
		t.Fatalf("got %q", tz)
	}
}
