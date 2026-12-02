// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestResetAllKeepsOnlyTheAuditLog(t *testing.T) {
	DataDir = t.TempDir()
	for _, f := range []string{
		"authorized_keys", "network.conf", "root-password.hash", "ssh-service",
		"dropbear/dropbear_ed25519_host_key", "chrony/nts/x.nts",
		"skvmd/password", "skvmd/totp", "skvmd/key.pem", "skvmd/cert.pem",
		"skvmd/audit.log", "skvmd/audit.log.1",
	} {
		p := filepath.Join(DataDir, f)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ResetAll(); err != nil {
		t.Fatal(err)
	}
	var left []string
	filepath.Walk(DataDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			r, _ := filepath.Rel(DataDir, p)
			left = append(left, r)
		}
		return nil
	})
	sort.Strings(left)
	if len(left) != 2 || left[0] != "skvmd/audit.log" || left[1] != "skvmd/audit.log.1" {
		t.Fatalf("left after reset: %q", left)
	}
}
