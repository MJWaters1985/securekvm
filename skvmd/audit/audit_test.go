// SPDX-License-Identifier: GPL-2.0-only

package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordAndRecent(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir, nil)
	l.Record("login_ok", "1.2.3.4", "")
	l.Record("logout", "1.2.3.4", "")
	got := l.Recent(10)
	if len(got) != 2 || got[0].Event != "logout" || got[1].Event != "login_ok" {
		t.Fatalf("got %+v", got)
	}
	st, err := os.Stat(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir, nil)
	detail := strings.Repeat("x", 1000)
	for i := 0; i < 1200; i++ { // ~1.2 MB, forces one rotation
		l.Record("e", "", fmt.Sprintf("%d %s", i, detail))
	}
	if _, err := os.Stat(filepath.Join(dir, "audit.log.1")); err != nil {
		t.Fatal("no rotation:", err)
	}
	got := l.Recent(3)
	if len(got) != 3 || !strings.HasPrefix(got[0].Detail, "1199 ") {
		t.Fatalf("newest entry wrong: %q", got[0].Detail[:10])
	}
}

func TestClockUnset(t *testing.T) {
	l := Open(t.TempDir(), nil)
	l.now = func() time.Time { return time.Unix(14, 0) }
	l.uptime = func() float64 { return 14.5 }
	l.Record("service_start", "", "")
	l.now = func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) }
	l.Record("login_ok", "1.2.3.4", "")
	got := l.Recent(2)
	if got[0].Uptime != 0 || got[1].Uptime != 14.5 {
		t.Fatalf("got %+v", got)
	}
}
